import { ReactNode, useId, useState } from 'react';
import { useTranslation } from 'react-i18next';

// The Yivi privacy policy, in the language of the page.
export const privacyPolicyUrl = (language: string) =>
  language === 'en' ? 'https://yivi.app/en/privacy/' : 'https://yivi.app/privacy/';

export function PrivacyPolicyLink({ children }: { children: ReactNode }) {
  const { i18n } = useTranslation();
  return (
    <a href={privacyPolicyUrl(i18n.language)} target="_blank" rel="noopener noreferrer">
      {children}
    </a>
  );
}

// InfoHelper is a small "i" button that shows an explanation below it.
export function InfoHelper({ label, children }: { label: string; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  const id = useId();
  return (
    <>
      <button
        type="button"
        className="info-button"
        aria-expanded={open}
        aria-controls={id}
        aria-label={label}
        onClick={() => setOpen(!open)}
      >
        i
      </button>
      {open && (
        <div id={id} className="info-text">
          {children}
        </div>
      )}
    </>
  );
}

// The illustrations of the steps, from the Yivi blog post about this flow.
const card = (x: number, y: number) => (
  <g transform={`translate(${x} ${y})`}>
    <rect x="0" y="0" width="86" height="52" rx="6" fill="#fff" stroke="#9a9a9a" strokeWidth="1.2" />
    <rect x="9" y="9" width="15" height="10" rx="2" fill="#f5a300" />
    <rect x="9" y="31" width="44" height="4" rx="2" fill="#e3e3e3" />
    <rect x="9" y="39" width="30" height="4" rx="2" fill="#e3e3e3" />
  </g>
);

const row = (y: number, width: number, color = '#c8c8c8', amount = '#9a9a9a') => (
  <g key={y}>
    <circle cx="38" cy={y + 2} r="3.5" fill={color} />
    <rect x="48" y={y} width={width} height="4" rx="2" fill="#e3e3e3" />
    <rect x="104" y={y} width="14" height="4" rx="1" fill={amount} />
  </g>
);

const walletCard = (y: number, color: string) => (
  <g key={y}>
    <rect x="53" y={y} width="54" height="24" rx="4" fill={color} />
    <rect x="59" y={y + 7} width="24" height="3" rx="1.5" fill="#fff" />
    <rect x="59" y={y + 13} width="16" height="3" rx="1.5" fill="#fff" />
  </g>
);

function Illustration({ children }: { children: ReactNode }) {
  return (
    <svg viewBox="0 0 160 138" aria-hidden="true" className="flow-illustration">
      {children}
    </svg>
  );
}

// FlowSteps explains, on the home page, what happens in which order and where
// the data is at every step.
export function FlowSteps() {
  const { t } = useTranslation();
  const steps: { key: string; illustration: ReactNode }[] = [
    {
      key: 'accounts',
      illustration: (
        <Illustration>
          {card(23, 17)}
          {card(37, 43)}
          {card(51, 69)}
        </Illustration>
      ),
    },
    {
      key: 'transactions',
      illustration: (
        <Illustration>
          <rect x="26" y="8" width="108" height="122" fill="#fff" stroke="#ddd" />
          {[46, 40, 50, 38, 46, 42].map((width, i) => row(22 + i * 17, width))}
        </Illustration>
      ),
    },
    {
      key: 'categorization',
      illustration: (
        <Illustration>
          <rect x="26" y="6" width="108" height="126" fill="#fff" stroke="#ddd" />
          {row(18, 44, '#e12747', '#e12747')}
          {row(33, 44, '#e12747', '#e12747')}
          {row(48, 44, '#9cc8e6', '#9cc8e6')}
          {row(63, 44, '#f5a300', '#f5a300')}
          {(['income', 'housing', 'benefits'] as const).map((name, i) => (
            <g key={name}>
              <circle cx="38" cy={90 + i * 14} r="3.5" fill={['#e12747', '#9cc8e6', '#f5a300'][i]} />
              <text x="47" y={93 + i * 14} fontSize="12" fill="#333">
                {t(`flow_legend_${name}`)}
              </text>
            </g>
          ))}
        </Illustration>
      ),
    },
    {
      key: 'yivi',
      illustration: (
        <Illustration>
          <rect x="48" y="6" width="64" height="124" rx="10" fill="#fff" stroke="#222" strokeWidth="2" />
          <rect x="70" y="11" width="20" height="3" rx="1.5" fill="#222" />
          {walletCard(24, '#e12747')}
          {walletCard(54, '#9cc8e6')}
          {walletCard(84, '#f5a300')}
        </Illustration>
      ),
    },
  ];

  return (
    <ol className="flow" aria-label={t('flow_label')}>
      {steps.map((step, i) => (
        <li key={step.key} className="flow-step">
          {step.illustration}
          <div className="flow-title">
            <span className="flow-number">{i + 1}</span> {t(`flow_${step.key}_title`)}
            <InfoHelper label={t('flow_info_label', { step: t(`flow_${step.key}_title`) })}>
              {t(`flow_${step.key}_info`)}{' '}
              <PrivacyPolicyLink>{t('privacy_policy')}</PrivacyPolicyLink>
            </InfoHelper>
          </div>
          <div className="flow-description">{t(`flow_${step.key}_description`)}</div>
        </li>
      ))}
    </ol>
  );
}
