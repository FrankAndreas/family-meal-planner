import { useEffect, useId, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { fetchArticles, type ShoppingLine } from '../../shopping';
import { BUTTON_SECONDARY, FIELD } from '../../ui';

interface LineNameProps {
    line: ShoppingLine;
    busy: boolean;
    // null: back to the recipes' name. True if it worked
    onRename: (name: string | null) => Promise<boolean>;
    onClose: () => void;
}

// What the family calls a line, kept for later lists (issue #70). Bring!'s own names are offered while typing: only
// those get an icon and their aisle there
export default function LineName({ line, busy, onRename, onClose }: LineNameProps) {
    const { t } = useTranslation();
    const id = useId();
    const [name, setName] = useState(line.name);
    const [articles, setArticles] = useState<string[]>([]);

    useEffect(() => {
        let current = true;
        // Without them the name can still be typed
        fetchArticles()
            .then((names) => current && setArticles(names))
            .catch(() => {});
        return () => {
            current = false;
        };
    }, []);

    const save = async (to: string | null) => {
        if (await onRename(to)) onClose();
    };
    const submit = (e: FormEvent) => {
        e.preventDefault();
        void save(name.trim());
    };

    return (
        <form className="my-2 space-y-2 rounded-lg border border-line p-3" onSubmit={submit}>
            <label className="block space-y-1">
                <span className="block text-sm text-ink">{t('shopping.newName', { name: line.name })}</span>
                <input
                    className={`${FIELD} w-full`}
                    maxLength={100}
                    required
                    autoFocus
                    list={`${id}-articles`}
                    aria-describedby={`${id}-hint`}
                    value={name}
                    onChange={(e) => setName(e.target.value)}
                />
            </label>
            <datalist id={`${id}-articles`}>
                {articles.map((article) => (
                    <option key={article} value={article} />
                ))}
            </datalist>
            <p id={`${id}-hint`} className="text-sm text-muted">
                {t('shopping.newNameHint')}
            </p>
            <div className="flex flex-wrap gap-2">
                <button type="submit" className={BUTTON_SECONDARY} disabled={busy || !name.trim()}>
                    {t('shopping.saveName')}
                </button>
                {line.renamed_from.length > 0 && (
                    <button type="button" className={BUTTON_SECONDARY} disabled={busy} onClick={() => void save(null)}>
                        {t('shopping.originalName', { names: line.renamed_from.join(', ') })}
                    </button>
                )}
                <button type="button" className={BUTTON_SECONDARY} onClick={onClose}>
                    {t('shopping.cancelName')}
                </button>
            </div>
        </form>
    );
}
