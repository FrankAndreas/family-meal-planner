import { useDroppable } from '@dnd-kit/core';
import { useTranslation } from 'react-i18next';
import { type PlanEntry, type Slot, weekdayKey } from '../../plan';
import Draggable from './Draggable';
import EntryChip from './EntryChip';

export type CellMode = 'plan' | 'move' | 'idle';

interface PlanCellProps {
    day: string;
    slot: Slot;
    entries: PlanEntry[];
    mode: CellMode;
    past: boolean;
    familySize: number;
    fill: string;
    onTap: () => void;
    onOpenEntry: (entry: PlanEntry) => void;
}

export default function PlanCell({ day, slot, entries, mode, past, familySize, fill, onTap, onOpenEntry }: PlanCellProps) {
    const { t } = useTranslation();
    const place = t('plan.place', { day: t(`weekdays.${weekdayKey(day)}`), slot: t(`plan.slots.${slot}`) });
    const label = mode === 'plan' ? t('plan.planOn', { place }) : mode === 'move' ? t('plan.moveTo', { place }) : t('plan.addTo', { place });
    const target = mode !== 'idle';
    const { setNodeRef, isOver } = useDroppable({ id: `cell|${day}|${slot}` });
    return (
        <div
            ref={setNodeRef}
            data-testid={`cell-${weekdayKey(day)}-${slot}`}
            className={`flex min-h-20 ${fill} flex-col gap-1 rounded-lg border p-0.5 ${
                isOver
                    ? 'border-accent-2 bg-accent-2/10'
                    : target
                      ? 'border-accent/50 bg-accent/5'
                      // A past day: a quiet background, not faded text (light themes 2026-11-29)
                      : past
                        ? 'border-dashed border-line bg-hover'
                        : 'border-dashed border-line'
            }`}
        >
            {entries.map((entry) => (
                <Draggable key={entry.id} id={`entry|${entry.id}`}>
                    <EntryChip entry={entry} familySize={familySize} onOpen={() => onOpenEntry(entry)} />
                </Draggable>
            ))}
            {/* The free part of the cell: plan the picked recipe here, move here, or add a note */}
            <button
                type="button"
                aria-label={label}
                onClick={onTap}
                className={`min-h-6 flex-1 rounded text-xs ${
                    target ? 'text-accent hover:bg-accent/10' : 'text-transparent hover:bg-hover hover:text-muted focus-visible:text-muted'
                }`}
            >
                {mode === 'plan' ? t('plan.planHere') : mode === 'move' ? t('plan.moveHere') : '+'}
            </button>
        </div>
    );
}
