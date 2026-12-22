import { useEffect, useMemo, useState } from 'react';
import { Link, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { ApiError, getTransactions } from '../api';
import { Alert, BankLogo, bankName, Page, translate, useDefinitions } from '../components';
import { BankStatus, ClassifiedTransaction, Definitions } from '../types';

// How many transactions are rendered at first and per "show more".
const PAGE_SIZE = 100;

const ALL = 'all';
const EXCLUDED = 'excluded';

// categoryName returns the name of the attribute an E1 code is summed into,
// or the code itself for codes that are on no card.
const categoryName = (tx: ClassifiedTransaction, definitions: Definitions | undefined, language: string) => {
  const attribute = definitions?.credentials
    .flatMap((credential) => credential.attributes)
    .find((a) => a.e1 !== undefined && a.e1 === tx.category);
  return translate(attribute?.name, language) ?? tx.category;
};

// InspectPage lists the transactions of all connected banks with the category
// each was given and whether it counts on a card. It is only available when
// the user chose to inspect before the analysis.
export default function InspectPage() {
  const navigate = useNavigate();
  const { t, i18n } = useTranslation();
  const { definitions, error: definitionsError } = useDefinitions();
  const [transactions, setTransactions] = useState<ClassifiedTransaction[] | undefined>();
  const [banks, setBanks] = useState<BankStatus[]>([]);
  const [filter, setFilter] = useState(ALL);
  const [query, setQuery] = useState('');
  const [limit, setLimit] = useState(PAGE_SIZE);

  useEffect(() => {
    getTransactions()
      .then((response) => {
        setBanks(response.banks ?? []);
        setTransactions(response.transactions);
      })
      .catch((err) => {
        const code = err instanceof ApiError ? err.code : 'error_default';
        // not ready yet (or anymore): the progress page knows where to go
        const target = code === 'error_not_ready' ? 'progress' : `error?code=${code}`;
        navigate(`/${i18n.language}/${target}`, { replace: true });
      });
  }, [navigate, i18n.language]);

  const locale = i18n.language === 'en' ? 'en-GB' : 'nl-NL';
  const formatAmount = (tx: ClassifiedTransaction) =>
    new Intl.NumberFormat(locale, { style: 'currency', currency: tx.currency || 'EUR' }).format(tx.amount);
  const formatDate = (value: string) => {
    const date = new Date(value + 'T00:00:00');
    return isNaN(date.getTime()) ? value : date.toLocaleDateString(locale, { day: 'numeric', month: 'short', year: 'numeric' });
  };

  // the cards that have transactions, in the order of the definitions
  const cards = useMemo(() => {
    const used = new Set((transactions ?? []).map((tx) => tx.credential).filter(Boolean));
    return (definitions?.credentials ?? []).filter((definition) => used.has(definition.key));
  }, [transactions, definitions]);

  const bankOf = useMemo(() => {
    const byProvider = new Map(banks.map((bank) => [bank.provider, bank]));
    return (tx: ClassifiedTransaction) => (tx.bank ? byProvider.get(tx.bank) : undefined);
  }, [banks]);

  const matching = useMemo(() => {
    const words = query.trim().toLowerCase();
    return (transactions ?? []).filter((tx) => {
      if (filter === EXCLUDED && !tx.excluded) return false;
      if (filter !== ALL && filter !== EXCLUDED && tx.credential !== filter) return false;
      if (!words) return true;
      return [tx.counterpart, tx.description, tx.category, categoryName(tx, definitions, i18n.language), tx.bank, bankOf(tx)?.name, tx.account]
        .some((text) => text?.toLowerCase().includes(words));
    });
  }, [transactions, bankOf, filter, query, definitions, i18n.language]);

  const counted = (transactions ?? []).filter((tx) => !tx.excluded).length;
  const shown = matching.slice(0, limit);

  return (
    <Page
      title={t('inspect_header')}
      footer={<><Link to={`/${i18n.language}/review`} id="back-button">{t('inspect_back')}</Link><div></div></>}
    >
      {definitionsError !== undefined && <Alert kind="danger">{t('definitions_error')}</Alert>}
      <p>{t('inspect_explanation')}</p>
      {transactions && (
        <>
          <p className="privacy-note">
            {t('inspect_summary', { total: transactions.length, counted, excluded: transactions.length - counted })}
          </p>
          <div className="inspect-filters">
            <label>
              {t('inspect_filter')}
              <select value={filter} onChange={(e) => { setFilter(e.target.value); setLimit(PAGE_SIZE); }}>
                <option value={ALL}>{t('inspect_filter_all')}</option>
                <option value={EXCLUDED}>{t('inspect_filter_excluded')}</option>
                {cards.map((definition) => (
                  <option key={definition.key} value={definition.key}>{translate(definition.name, i18n.language)}</option>
                ))}
              </select>
            </label>
            <label>
              {t('inspect_search')}
              <input
                type="search"
                value={query}
                placeholder={t('inspect_search_placeholder')}
                onChange={(e) => { setQuery(e.target.value); setLimit(PAGE_SIZE); }}
              />
            </label>
          </div>
          {matching.length === 0 ? (
            <p>{t('inspect_none')}</p>
          ) : (
            <>
              <ul className="transaction-list">
                {shown.map((tx, i) => {
                  const card = definitions?.credentials.find((definition) => definition.key === tx.credential);
                  return (
                    <li key={i} className={`transaction ${tx.excluded ? 'excluded' : ''}`}>
                      <div className="transaction-main">
                        <span className="transaction-name">{tx.counterpart || tx.description || '—'}</span>
                        <span className={`transaction-amount ${tx.amount < 0 ? 'paid' : 'received'}`}>{formatAmount(tx)}</span>
                      </div>
                      {tx.counterpart && tx.description && <div className="transaction-description">{tx.description}</div>}
                      <div className="transaction-meta">
                        {bankOf(tx)?.logo_url && <BankLogo bank={bankOf(tx)} />}
                        {[formatDate(tx.date), bankOf(tx) ? bankName(bankOf(tx)!) : tx.bank, tx.account].filter(Boolean).join(' · ')}
                      </div>
                      <div className="transaction-category">
                        <span className="category" title={tx.category}>
                          {tx.category ? categoryName(tx, definitions, i18n.language) : t('inspect_no_category')}
                        </span>
                        {tx.category && tx.confidence !== undefined && (
                          <span className="confidence">{t('inspect_confidence', { percent: Math.round(tx.confidence * 100) })}</span>
                        )}
                      </div>
                      <div className="transaction-outcome">
                        {tx.excluded
                          ? t(`inspect_excluded_${tx.excluded}`)
                          : `${t('inspect_counted')} ${translate(card?.name, i18n.language) ?? tx.credential}`}
                      </div>
                    </li>
                  );
                })}
              </ul>
              <p className="privacy-note">{t('inspect_showing', { shown: shown.length, matching: matching.length })}</p>
              {shown.length < matching.length && (
                <button type="button" className="secondary" onClick={() => setLimit(limit + PAGE_SIZE)}>
                  {t('inspect_more')}
                </button>
              )}
            </>
          )}
        </>
      )}
    </Page>
  );
}
