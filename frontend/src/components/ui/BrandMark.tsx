import './BrandMark.css';

// Three strands joining into one line: the panel's many protocols run as one service.
export default function BrandMark({ size = 32, className }: { size?: number; className?: string }) {
  return (
    <svg
      className={['mf-brand-mark', className].filter(Boolean).join(' ')}
      width={size}
      height={size}
      viewBox="0 0 32 32"
      aria-hidden="true"
      focusable="false"
    >
      <rect x="0.75" y="0.75" width="30.5" height="30.5" rx="9" className="mf-brand-mark-tile" />
      <path
        d="M6.5 9.5c5.5 0 7.5 6.5 12.5 6.5M6.5 22.5c5.5 0 7.5-6.5 12.5-6.5M6.5 16H19"
        className="mf-brand-mark-strand"
      />
      <path d="M19 16h7" className="mf-brand-mark-trunk" />
      <circle cx="19" cy="16" r="2.6" className="mf-brand-mark-knot" />
    </svg>
  );
}
