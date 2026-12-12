import { useId, useState, type CSSProperties, type ReactNode } from 'react';
import { cssVar } from '@devilgenius/airgate-theme';

const badgeStyle: CSSProperties = {
  display: 'inline-block',
  padding: '0.0625rem 0.375rem',
  borderRadius: '9999px',
  fontSize: '0.6875rem',
  fontWeight: 600,
  lineHeight: 1.4,
  color: cssVar('primary'),
  backgroundColor: cssVar('primarySubtle'),
};

export function CredentialPanel({ badges, children }: { badges: string[]; children: ReactNode }) {
  const [expanded, setExpanded] = useState(false);
  const panelId = useId();
  return (
    <div style={{
      width: '100%', boxSizing: 'border-box',
      border: `1px solid ${cssVar('border')}`, borderRadius: cssVar('radiusLg'),
      backgroundColor: cssVar('surfaceSecondary'),
    }}>
      <button
        type="button"
        aria-expanded={expanded}
        aria-controls={expanded ? panelId : undefined}
        onClick={() => setExpanded((open) => !open)}
        style={{
          display: 'flex', alignItems: 'center', gap: '0.5rem', flexWrap: 'wrap',
          width: '100%', boxSizing: 'border-box', padding: '0.5rem 0.75rem',
          border: 'none', backgroundColor: 'transparent', cursor: 'pointer', textAlign: 'left',
        }}
      >
        <span style={{ fontSize: '0.8125rem', fontWeight: 600, color: cssVar('text') }}>账号凭证</span>
        {badges.map((badge) => <span key={badge} style={badgeStyle}>{badge}</span>)}
        <span aria-hidden="true" style={{
          marginLeft: 'auto', color: cssVar('textTertiary'), fontSize: '0.75rem',
          transform: expanded ? 'rotate(180deg)' : 'none', transition: 'transform 0.15s',
        }}>▾</span>
      </button>
      {expanded && (
        <div id={panelId} style={{ display: 'flex', flexDirection: 'column', gap: '0.75rem', padding: '0 0.75rem 0.75rem' }}>
          {children}
        </div>
      )}
    </div>
  );
}

export function CredentialInput({ label, value, placeholder, onChange, style }: {
  label: string;
  value: string;
  placeholder?: string;
  onChange?: (value: string) => void;
  style: CSSProperties;
}) {
  const [focused, setFocused] = useState(false);
  return (
    <div style={{ position: 'relative' }}>
      <input
        aria-label={label}
        type={focused ? 'text' : 'password'}
        autoComplete="off"
        spellCheck={false}
        style={style}
        placeholder={placeholder}
        value={value}
        readOnly={!onChange}
        onChange={(event) => onChange?.(event.target.value)}
        onFocus={() => setFocused(true)}
        onBlur={() => setFocused(false)}
      />
      {value && !focused && (
        <span aria-hidden="true" style={{
          position: 'absolute', inset: '1px', display: 'grid', placeItems: 'center',
          borderRadius: cssVar('radiusMd'), backgroundColor: cssVar('fieldBackground'),
          color: cssVar('textTertiary'), fontSize: '0.75rem', letterSpacing: '0.05em', pointerEvents: 'none',
        }}>聚焦查看凭证</span>
      )}
    </div>
  );
}
