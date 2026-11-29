import { useTranslation } from 'react-i18next';
import { ICON_OFF } from '../../ui';

interface StarsProps {
    value: number | null;
    // Without onChange the stars are only shown; tapping the current value again removes the rating
    onChange?: (stars: number | null) => void;
    size?: 'sm' | 'lg';
    // What the shown stars stand for, for screen readers (default: just the value)
    label?: string;
}

export default function Stars({ value, onChange, size = 'sm', label }: StarsProps) {
    const { t } = useTranslation();
    const filled = Math.round(value ?? 0);
    const text = size === 'lg' ? 'text-3xl' : 'text-sm';
    if (!onChange) {
        return (
            <span role="img" className={`${text} tracking-tight text-warning`} aria-label={label ?? t('recipes.ratingShown', { value: value ?? 0 })}>
                {[1, 2, 3, 4, 5].map((n) => (
                    <span key={n} className={n <= filled ? '' : ICON_OFF}>
                        ★
                    </span>
                ))}
            </span>
        );
    }
    return (
        <span className="inline-flex">
            {[1, 2, 3, 4, 5].map((n) => (
                <button
                    key={n}
                    type="button"
                    aria-label={t('recipes.rate', { count: n })}
                    onClick={() => onChange(n === value ? null : n)}
                    className={`${text} min-h-6 min-w-6 px-1 ${n <= filled ? 'text-warning' : ICON_OFF} hover:text-warning`}
                >
                    ★
                </button>
            ))}
        </span>
    );
}
