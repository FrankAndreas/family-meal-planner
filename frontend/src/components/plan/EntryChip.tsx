import { useTranslation } from 'react-i18next';
import { formatAmount } from '../../amounts';
import type { Language } from '../../i18n';
import type { PlanEntry } from '../../plan';

interface EntryChipProps {
    entry: PlanEntry;
    familySize: number;
    onOpen: () => void;
}

export default function EntryChip({ entry, familySize, onOpen }: EntryChipProps) {
    const { t, i18n } = useTranslation();
    const title = entry.recipe ? entry.recipe.title : entry.note;
    // A skipped dinner: struck through (fading it, or muted text on the chip's tint, fell under 4.5:1 on white,
    // light themes 2026-11-29)
    const ink = entry.eaten ? 'text-ink' : 'text-ink line-through';
    const style = entry.recipe
        ? `border-accent/40 bg-accent/15 ${ink}`
        : `border-line-strong/30 bg-pressed italic ${ink}`;
    return (
        <button
            type="button"
            onClick={(e) => {
                e.stopPropagation();
                onOpen();
            }}
            className={`block w-full hyphens-auto rounded-md border px-1 py-1 text-left text-xs leading-tight [overflow-wrap:anywhere] ${style}`}
        >
            <span className={entry.recipe_deleted ? 'line-through' : ''}>{title}</span>
            {entry.recipe_deleted && <span className="ml-1 text-muted">{t('plan.deleted')}</span>}
            {/* People only when they differ from the family: the usual case needs no reading */}
            {entry.people !== null && entry.people !== familySize && (
                <span className="ml-1 font-semibold">
                    {t('plan.peopleShort', { amount: formatAmount(entry.people, i18n.language as Language) })}
                </span>
            )}
        </button>
    );
}
