import { useRef, type KeyboardEvent, type ReactNode } from 'react';

export interface SubPillOption<T extends string> {
  value: T;
  label: ReactNode;
  icon?: ReactNode;
}

interface SubPillsProps<T extends string> {
  label: string;
  options: SubPillOption<T>[];
  value: T | undefined;
  onChange: (value: T) => void;
  /** The tab panel the pills control. */
  controls: string;
  idPrefix: string;
  size?: 'large' | 'small';
}

// Pills wrap onto a second line instead of hiding tabs behind a scroll or a "more" menu on a phone.
export default function SubPills<T extends string>({
  label,
  options,
  value,
  onChange,
  controls,
  idPrefix,
  size = 'large',
}: SubPillsProps<T>) {
  const refs = useRef<(HTMLButtonElement | null)[]>([]);

  const onKeyDown = (event: KeyboardEvent<HTMLButtonElement>, index: number) => {
    const rtl = getComputedStyle(event.currentTarget).direction === 'rtl';
    const step = { ArrowRight: rtl ? -1 : 1, ArrowLeft: rtl ? 1 : -1 }[event.key];
    if (!step) return;
    event.preventDefault();
    const next = (index + step + options.length) % options.length;
    refs.current[next]?.focus();
    onChange(options[next].value);
  };

  return (
    <div className={`sub-pills sub-pills-${size}`} role="tablist" aria-label={label}>
      {options.map((option, index) => {
        const selected = option.value === value;
        return (
          <button
            key={option.value}
            ref={(el) => {
              refs.current[index] = el;
            }}
            id={`${idPrefix}-${option.value}`}
            type="button"
            role="tab"
            aria-selected={selected}
            aria-controls={controls}
            tabIndex={selected ? 0 : -1}
            className={selected ? 'sub-pill is-selected' : 'sub-pill'}
            onClick={() => onChange(option.value)}
            onKeyDown={(event) => onKeyDown(event, index)}
          >
            {option.icon && (
              <span className="sub-pill-icon" aria-hidden="true">
                {option.icon}
              </span>
            )}
            <span className="sub-pill-label">{option.label}</span>
          </button>
        );
      })}
    </div>
  );
}
