import { ReactNode, useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { getDefinitions } from './api';
import { AttributeDefinition, BankStatus, Credential, CredentialDefinition, Definitions, Translated } from './types';

export function Page({ title, children, footer }: { title: string; children: ReactNode; footer?: ReactNode }) {
  return (
    <div id="container">
      <header>
        <h1>{title}</h1>
      </header>
      <main>
        <div className="content">{children}</div>
      </main>
      <footer>
        <div className="actions">{footer}</div>
      </footer>
    </div>
  );
}

export function Alert({ kind, children }: { kind: 'success' | 'danger'; children: ReactNode }) {
  return (
    <div id="status-bar" className={`alert alert-${kind}`} role="alert">
      <div className="status-container">
        <div id="status">{children}</div>
      </div>
    </div>
  );
}

// Attributes that hold a count or date rather than a euro amount.
const PERIOD = new Set(['months', 'periodstart', 'periodend']);

export function useFormatAttribute() {
  const { i18n } = useTranslation();
  const locale = i18n.language === 'en' ? 'en-GB' : 'nl-NL';
  const euro = new Intl.NumberFormat(locale, { style: 'currency', currency: 'EUR', maximumFractionDigits: 0 });

  return (attribute: AttributeDefinition | undefined, name: string, value: string): string => {
    if (name === 'periodstart' || name === 'periodend') {
      const date = new Date(value + 'T00:00:00');
      return isNaN(date.getTime()) ? value : date.toLocaleDateString(locale, { day: 'numeric', month: 'long', year: 'numeric' });
    }
    // only attributes taken from E1 categories hold amounts
    if (attribute?.e1 && !PERIOD.has(name) && /^-?\d+$/.test(value)) {
      return euro.format(parseInt(value));
    }
    return value;
  };
}

export const translate = (text: Translated | undefined, language: string) =>
  text ? (language === 'en' ? text.en : text.nl) : undefined;

// The definitions, fetched once from the backend; undefined while loading.
export function useDefinitions(): { definitions?: Definitions; error?: unknown } {
  const [state, setState] = useState<{ definitions?: Definitions; error?: unknown }>({});
  useEffect(() => {
    let active = true;
    getDefinitions()
      .then((definitions) => active && setState({ definitions }))
      .catch((error) => active && setState({ error }));
    return () => {
      active = false;
    };
  }, []);
  return state;
}

// Rows in the order of the definition, then the period, then anything unknown.
export const orderedAttributes = (
  credential: Credential,
  definition: CredentialDefinition | undefined,
  period: AttributeDefinition[],
): [string, string, AttributeDefinition | undefined][] => {
  const known = [...(definition?.attributes ?? []), ...period];
  const rank = (name: string) => {
    const i = known.findIndex((a) => a.id === name);
    return i === -1 ? known.length : i;
  };
  return Object.entries(credential.attributes)
    .sort(([a], [b]) => rank(a) - rank(b) || a.localeCompare(b))
    .map(([name, value]) => [name, value, known.find((a) => a.id === name)]);
};

// isEmpty reports whether all amounts of a credential are zero.
export const isEmpty = (credential: Credential, definition: CredentialDefinition | undefined) =>
  !!definition?.e1_group && definition.attributes.every((a) => (credential.attributes[a.id] ?? '0') === '0');

// The icons for "cards" and "transactions": the same on the tabs and on
// every link that leads from the one to the other.
export function CardsIcon() {
  return (
    <svg className="ui-icon" viewBox="0 0 20 20" aria-hidden="true">
      <rect x="2" y="4" width="16" height="12" rx="2" fill="none" stroke="currentColor" strokeWidth="1.6" />
      <rect x="4.5" y="6.5" width="4" height="3" rx="0.8" fill="currentColor" />
      <path d="M4.5 13h7" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
    </svg>
  );
}

export function TransactionsIcon() {
  return (
    <svg className="ui-icon" viewBox="0 0 20 20" aria-hidden="true">
      <g stroke="currentColor" strokeWidth="1.6" strokeLinecap="round">
        <path d="M7 5h10M7 10h10M7 15h10" />
      </g>
      <circle cx="3.2" cy="5" r="1.3" fill="currentColor" />
      <circle cx="3.2" cy="10" r="1.3" fill="currentColor" />
      <circle cx="3.2" cy="15" r="1.3" fill="currentColor" />
    </svg>
  );
}

// CardIcon is the logo the card has in the Yivi scheme (and so in the app).
export function CardIcon({ credential }: { credential: string | undefined }) {
  return credential ? (
    <img className="card-icon" src={`/images/cards/${credential}.png`} alt="" />
  ) : (
    <span className="card-icon card-icon-none" />
  );
}

// AttributeTable shows the values of a card. With transactionsOf, an
// attribute that has transactions links to them.
export function AttributeTable({
  credential,
  definitions,
  transactionsOf,
}: {
  credential: Credential;
  definitions: Definitions;
  transactionsOf?: (attribute: string) => { count: number; to: string } | undefined;
}) {
  const { t, i18n } = useTranslation();
  const format = useFormatAttribute();
  const definition = definitions.credentials.find((c) => c.key === credential.key);
  return (
    <table className="attributes">
      <tbody>
        {orderedAttributes(credential, definition, definitions.period_attributes).map(([name, value, attribute]) => {
          const transactions = transactionsOf?.(name);
          return (
            <tr key={name} title={attribute?.e1}>
              <th>{translate(attribute?.name, i18n.language) ?? name}</th>
              <td>{format(attribute, name, value)}</td>
              {transactionsOf && (
                <td className="attribute-count">
                  {transactions && transactions.count > 0 && (
                    <Link
                      className="attribute-transactions"
                      to={transactions.to}
                      aria-label={t('review_transactions', { count: transactions.count })}
                      title={t('review_transactions', { count: transactions.count })}
                    >
                      <TransactionsIcon />
                      {transactions.count}
                    </Link>
                  )}
                </td>
              )}
            </tr>
          );
        })}
      </tbody>
    </table>
  );
}

export function CredentialTitle({ definition }: { definition: CredentialDefinition }) {
  const { i18n } = useTranslation();
  return (
    <div className="card-title">
      <CardIcon credential={definition.key} />
      <div>
        <h2>{translate(definition.name, i18n.language)}</h2>
        <p>{translate(definition.description, i18n.language)}</p>
      </div>
    </div>
  );
}

// bankName is the name of a bank as enablenow presents it, or its key.
export const bankName = (bank: BankStatus) => bank.name || bank.provider;

export function BankLogo({ bank }: { bank: BankStatus | undefined }) {
  // decorative: the name is always next to it
  return bank?.logo_url ? <img className="bank-logo" src={bank.logo_url} alt="" /> : <span className="bank-logo" />;
}

// BankList shows the connected banks; with onRemove each can be withdrawn.
export function BankList({ banks, onRemove, disabled }: { banks: BankStatus[]; onRemove?: (bank: BankStatus) => void; disabled?: boolean }) {
  const { t } = useTranslation();
  return (
    <ul className="bank-list">
      {banks.map((bank) => (
        <li key={bank.id} className={`bank bank-${bank.status}`}>
          <BankLogo bank={bank} />
          <span className="bank-name">{bankName(bank)}</span>
          <span className="bank-status">{t(`bank_status_${bank.status}`)}</span>
          {onRemove && (
            <button
              type="button"
              className="bank-remove"
              onClick={() => onRemove(bank)}
              disabled={disabled}
              aria-label={t('banks_remove_bank', { bank: bankName(bank) })}
            >
              {t('banks_remove')}
            </button>
          )}
        </li>
      ))}
    </ul>
  );
}

// FailedBanksAlert names the banks whose data is missing from the analysis.
export function FailedBanksAlert({ banks }: { banks: BankStatus[] | undefined }) {
  const { t } = useTranslation();
  const failed = (banks ?? []).filter((bank) => bank.status === 'failed').map(bankName);
  if (failed.length === 0) return null;
  return <Alert kind="danger">{t('review_failed_banks', { banks: failed.join(', ') })}</Alert>;
}
