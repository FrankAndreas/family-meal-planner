#!/usr/bin/env bash
# Holds the Go backend's API types against the frontend's: generates apiSchema.ts from the Go backend's `openapi`
# output (into a temporary file, with the frontend's own openapi-typescript), strips the comments from it and from
# the frontend's, and diffs the two. An empty diff means the frontend's types fit the Go API.
# Every difference is fixed in the Go types and tags, never in the frontend, except the listed ones (the node block below,
# each with its reason).
# Limits (lengths, numbers), formats (date, date-time) and default values are not compared: the generated types carry them
# at most in their comments.
#
# Huma writes a schema's properties in alphabetical order, FastAPI in the order of the fields, so both sides are
# generated with --alphabetize, the frontend's from frontend/openapi.json: the snapshot its apiSchema.ts is generated
# from (the frontend's `check-types` fails when they differ), so that is the same file without the field order.
#
# By default only the types (`components`) are compared. --full compares the whole file: also every route's path, method,
# parameters, request body and success answers. Two things of the routes are taken out on both sides first, since nothing
# in the frontend uses them:
#   - the tail FastAPI adds to an operation's id (path and method: create_thing_api_things_post -> create_thing)
#   - the declared error answer: FastAPI declares a 422, Huma a default. Any other error answer is compared
#   scripts/compare-api-types.sh [--full]
# --full is for looking: the routes differ in what Huma can't say (a body that isn't JSON, the operation ids of Swissmilk's
# two routes, the query parameters' nullability), none of which the frontend's types use.
set -euo pipefail
cd "$(dirname "$0")/.."

full=false
case "${1:-}" in
    "") ;;
    --full) full=true ;;
    *) echo "usage: $0 [--full]" >&2; exit 2 ;;
esac

# A stale frontend/openapi.json (or apiSchema.ts) would make the comparison meaningless
(cd frontend && npm run --silent check-types)

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

GO_DIR=backend-go scripts/go-dev.sh go run ./cmd/meal-planner openapi > "$tmp/go.json"
cp frontend/openapi.json "$tmp/frontend.json"
# The listed differences, taken out of both sides before they are compared. Each has its reason; anything else that
# differs is fixed in the Go types and tags.
node - "$tmp/go.json" "$tmp/frontend.json" <<'EOF'
const fs = require('node:fs');
const [goFile, frontendFile] = process.argv.slice(2);
const go = JSON.parse(fs.readFileSync(goFile, 'utf8'));
const frontend = JSON.parse(fs.readFileSync(frontendFile, 'utf8'));
const goSchemas = go.components.schemas;
const schemas = frontend.components.schemas;

// 1. Python's routes with no response model answer an untyped object; Go's answer has a type of its own that the
//    frontend doesn't read. Only the Go side has these schemas.
for (const name of ['ConfigOut', 'HubLinkOut', 'Count_itemsResponse', 'Receive_mailResponse']) {
    if (!goSchemas[name]) throw new Error(`allow-list: Go has no schema ${name} any more`);
    delete goSchemas[name];
}
// ... and the routes' answers with them (Python's are `{}`)
const untyped = node => {
    if (!node || typeof node !== 'object') return;
    for (const [key, value] of Object.entries(node)) {
        if (value && typeof value.$ref === 'string' && /\/(ConfigOut|HubLinkOut|Count_itemsResponse|Receive_mailResponse)$/.test(value.$ref)) node[key] = {};
        else untyped(value);
    }
};
untyped(go.paths);

// 2. Huma can't mark a struct pointer nullable: a property that is a schema or null in Python is the schema alone in
//    Go (the field is a pointer, null when it is nil).
for (const [name, property] of [['EntryOut', 'recipe'], ['RecipeOut', 'original'], ['RecipeOut', 'source_mail'], ['ShoppingStateOut', 'list']]) {
    const found = schemas[name].properties[property];
    const ref = found.anyOf && found.anyOf.find(one => one.$ref);
    if (!ref || found.anyOf.length !== 2) throw new Error(`allow-list: ${name}.${property} is no longer a nullable reference`);
    schemas[name].properties[property] = ref;
}

// 3. Python's enums InboxKind and InboxStatus are schemas of their own; Huma makes schemas only of structs, so Go has
//    the same values inline.
const inline = { InboxKind: schemas.InboxKind, InboxStatus: schemas.InboxStatus };
const replace = node => {
    if (!node || typeof node !== 'object') return;
    for (const [key, value] of Object.entries(node)) {
        const name = value && typeof value.$ref === 'string' && value.$ref.replace('#/components/schemas/', '');
        if (name in inline) node[key] = JSON.parse(JSON.stringify(inline[name]));
        else replace(value);
    }
};
replace(frontend.paths);
replace(schemas);
delete schemas.InboxKind;
delete schemas.InboxStatus;

// 4. A string enum or null: FastAPI writes anyOf [the enum, null], Huma one schema with type [string, null]; the same
//    values (openapi-typescript writes the first with brackets).
const nullable = node => {
    if (!node || typeof node !== 'object') return;
    if (node.anyOf && node.anyOf.length === 2 && node.anyOf[0].enum && node.anyOf[1].type === 'null') {
        const { enum: values } = node.anyOf[0];
        delete node.anyOf;
        Object.assign(node, { enum: [...values, null], type: ['string', 'null'] });
    }
    Object.values(node).forEach(nullable);
};
nullable(frontend.paths);
nullable(schemas);

fs.writeFileSync(goFile, JSON.stringify(go));
fs.writeFileSync(frontendFile, JSON.stringify(frontend));
EOF

if $full; then
    node - "$tmp/go.json" "$tmp/frontend.json" <<'EOF'
const fs = require('node:fs');
for (const file of process.argv.slice(2)) {
    const doc = JSON.parse(fs.readFileSync(file, 'utf8'));
    for (const [path, operations] of Object.entries(doc.paths)) {
        for (const [method, operation] of Object.entries(operations)) {
            const tail = `${path.replace(/\W/g, '_')}_${method}`;
            if (operation.operationId.endsWith(tail)) operation.operationId = operation.operationId.slice(0, -tail.length);
            for (const status of ['422', 'default']) delete operation.responses[status];
        }
    }
    fs.writeFileSync(file, JSON.stringify(doc));
}
EOF
fi
(cd frontend && for side in go frontend; do
    npx --no-install openapi-typescript "$tmp/$side.json" --alphabetize -o "$tmp/$side.ts" >/dev/null
done)

# Without comments, and (unless --full) only the components section
strip() {
    perl -0pe 's{^[ \t]*/\*.*?\*/[ \t]*\n}{}gms; s{[ \t]*/\*\*.*?\*/}{}gs' "$1" | {
        if $full; then cat; else sed -n '/^export interface components {/,/^export type \$defs/p'; fi
    }
}
strip "$tmp/go.ts" > "$tmp/go.stripped.ts"
strip "$tmp/frontend.ts" > "$tmp/frontend.stripped.ts"

# Two empty files would be "equal"
for side in go frontend; do
    if [ ! -s "$tmp/$side.stripped.ts" ]; then
        echo "$0: nothing left to compare of $side.ts: did openapi-typescript's output change?" >&2
        exit 1
    fi
done

if diff -u --label frontend/src/apiSchema.ts --label "Go backend" "$tmp/frontend.stripped.ts" "$tmp/go.stripped.ts"; then
    echo "The Go API's types match the frontend's ($($full && echo whole file || echo components))."
else
    exit 1
fi
