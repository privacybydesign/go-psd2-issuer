import { ReactNode, useEffect, useId, useMemo, useRef, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { BankLogo, bankName, CardIcon, CardsIcon, translate, useFormatAttribute } from '../components';
import { BankStatus, ClassifiedTransaction, Credential, CredentialDefinition, Definitions } from '../types';

// How many transactions are rendered at first and per "show more".
const PAGE_SIZE = 100;

// The value of the "show" parameter for the transactions that count nowhere.
const EXCLUDED = 'excluded';

// accountKey identifies the bank account a transaction is on.
const accountKey = (tx: ClassifiedTransaction) => `${tx.bank ?? ''}|${tx.account ?? ''}`;

const attributeOf = (tx: ClassifiedTransaction, definitions: Definitions | undefined) =>
  definitions?.credentials.find((c) => c.key === tx.credential)?.attributes.find((a) => a.id === tx.attribute);

// categoryName returns the name of the attribute an E1 code is summed into,
// or the code itself for codes that are on no card.
const categoryName = (tx: ClassifiedTransaction, definitions: Definitions | undefined, language: string) => {
  const attribute =
    attributeOf(tx, definitions) ??
    definitions?.credentials.flatMap((c) => c.attributes).find((a) => a.e1 !== undefined && a.e1 === tx.category);
  return translate(attribute?.name, language) ?? tx.category;
};

type FilterOption = { value: string; label: string; count: number; icon?: ReactNode };

// IconFilter is a dropdown of options with an icon and a number of
// transactions each (a native select cannot show the icons). It is used for
// the cards and for the bank accounts.
function IconFilter({ title, options, value, onChange }: { title: string; options: FilterOption[]; value: string; onChange: (value: string) => void }) {
  const id = useId();
  const [open, setOpen] = useState(false);
  const root = useRef<HTMLDivElement>(null);
  const current = options.find((option) => option.value === value) ?? options[0];

  // a click elsewhere or Escape closes the list
  useEffect(() => {
    if (!open) return;
    const outside = (e: MouseEvent) => !root.current?.contains(e.target as Node) && setOpen(false);
    const escape = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false);
    document.addEventListener('mousedown', outside);
    document.addEventListener('keydown', escape);
    return () => {
      document.removeEventListener('mousedown', outside);
      document.removeEventListener('keydown', escape);
    };
  }, [open]);

  const content = (option: FilterOption) => (
    <>
      {option.icon}
      <span className="filter-label">{option.label}</span>
      <span className="count">{option.count}</span>
    </>
  );

  return (
    <div className="card-filter" ref={root}>
      <span className="filter-title" id={`${id}-title`}>{title}</span>
      <button
        type="button"
        className="filter-button"
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-labelledby={`${id}-title ${id}-current`}
        onClick={() => setOpen(!open)}
      >
        <span id={`${id}-current`} className="filter-current">{content(current)}</span>
        <span className="filter-arrow" aria-hidden="true">▾</span>
      </button>
      {open && (
        <ul className="filter-options" role="listbox" aria-labelledby={`${id}-title`}>
          {options.map((option) => (
            <li key={option.value} role="presentation">
              <button
                type="button"
                role="option"
                aria-selected={option.value === current.value}
                onClick={() => { onChange(option.value); setOpen(false); }}
              >
                {content(option)}
              </button>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

// TransactionsPanel is the transactions tab of the review page: the
// transactions of all connected banks with the category each was given and
// the card it counts on. The user gets here from a card or an amount on the
// cards tab, and from every transaction to its category and card: the filter
// lives in the URL (?card=…&attribute=…, ?show=excluded).
export function TransactionsPanel({
  transactions,
  banks,
  credentials,
  definitions,
}: {
  transactions: ClassifiedTransaction[];
  banks: BankStatus[];
  credentials: Credential[];
  definitions: Definitions | undefined;
}) {
  const { t, i18n } = useTranslation();
  const [params, setParams] = useSearchParams();
  const formatAttribute = useFormatAttribute();
  const [query, setQuery] = useState('');
  const [limit, setLimit] = useState(PAGE_SIZE);

  const card = params.get('card') ?? undefined;
  const attribute = card ? (params.get('attribute') ?? undefined) : undefined;
  const excludedOnly = !card && params.get('show') === EXCLUDED;
  const account = params.get('account') ?? undefined;

  const locale = i18n.language === 'en' ? 'en-GB' : 'nl-NL';
  const formatAmount = (tx: ClassifiedTransaction) =>
    new Intl.NumberFormat(locale, { style: 'currency', currency: tx.currency || 'EUR' }).format(tx.amount);
  const formatDate = (value: string) => {
    const date = new Date(value + 'T00:00:00');
    return isNaN(date.getTime()) ? value : date.toLocaleDateString(locale, { day: 'numeric', month: 'short' });
  };
  const formatMonth = (value: string) => {
    const date = new Date(value + '-01T00:00:00');
    return isNaN(date.getTime()) ? value : date.toLocaleDateString(locale, { month: 'long', year: 'numeric' });
  };

  // show changes the card filter; the bank account that is chosen stays
  const show = (next: { card?: string; attribute?: string; excluded?: boolean }, nextAccount = account) => {
    const search = new URLSearchParams();
    if (next.card) search.set('card', next.card);
    if (next.card && next.attribute) search.set('attribute', next.attribute);
    if (next.excluded) search.set('show', EXCLUDED);
    if (nextAccount) search.set('account', nextAccount);
    setParams(search);
    setLimit(PAGE_SIZE);
  };

  const bankOf = useMemo(() => {
    const byProvider = new Map(banks.map((bank) => [bank.provider, bank]));
    return (tx: ClassifiedTransaction) => (tx.bank ? byProvider.get(tx.bank) : undefined);
  }, [banks]);

  // the bank accounts the transactions are on, for the filter
  const accounts = useMemo(() => {
    const result = new Map<string, { tx: ClassifiedTransaction; count: number }>();
    for (const tx of transactions) {
      const key = accountKey(tx);
      const entry = result.get(key);
      if (entry) entry.count++;
      else result.set(key, { tx, count: 1 });
    }
    return result;
  }, [transactions]);
  // an account that does not exist (anymore) filters nothing
  const chosenAccount = account !== undefined && accounts.has(account) ? account : undefined;
  const ofAccount = useMemo(
    () => (chosenAccount === undefined ? transactions : transactions.filter((tx) => accountKey(tx) === chosenAccount)),
    [transactions, chosenAccount],
  );

  // how many transactions count on each card and attribute
  const counts = useMemo(() => {
    const result = new Map<string, number>();
    const add = (key: string) => result.set(key, (result.get(key) ?? 0) + 1);
    for (const tx of ofAccount) {
      if (tx.excluded || !tx.credential) {
        add(EXCLUDED);
      } else {
        add(tx.credential);
        add(`${tx.credential}.${tx.attribute}`);
      }
    }
    return result;
  }, [ofAccount]);

  // the cards that have transactions, in the order of the definitions
  const cards = useMemo(
    () => (definitions?.credentials ?? []).filter((definition) => counts.has(definition.key)),
    [definitions, counts],
  );
  const selected: CredentialDefinition | undefined = definitions?.credentials.find((c) => c.key === card);
  const selectedValues = credentials.find((c) => c.key === card)?.attributes;

  const matching = useMemo(() => {
    const words = query.trim().toLowerCase();
    return ofAccount.filter((tx) => {
      if (excludedOnly && !tx.excluded) return false;
      if (card && (tx.excluded || tx.credential !== card)) return false;
      if (attribute && tx.attribute !== attribute) return false;
      if (!words) return true;
      return [tx.counterpart, tx.description, tx.category, categoryName(tx, definitions, i18n.language), tx.bank, bankOf(tx)?.name, tx.account]
        .some((text) => text?.toLowerCase().includes(words));
    });
  }, [ofAccount, bankOf, card, attribute, excludedOnly, query, definitions, i18n.language]);

  const total = ofAccount.length;
  const excluded = counts.get(EXCLUDED) ?? 0;

  // the transactions that are shown, per month
  const months = useMemo(() => {
    const result: { month: string; transactions: ClassifiedTransaction[] }[] = [];
    for (const tx of matching.slice(0, limit)) {
      const month = tx.date.slice(0, 7);
      if (result[result.length - 1]?.month !== month) {
        result.push({ month, transactions: [] });
      }
      result[result.length - 1].transactions.push(tx);
    }
    return result;
  }, [matching, limit]);
  const shown = Math.min(limit, matching.length);

  const options: FilterOption[] = [
    { value: '', label: t('inspect_filter_all'), count: total },
    ...cards.map((definition) => ({
      value: definition.key,
      label: translate(definition.name, i18n.language) ?? definition.key,
      count: counts.get(definition.key) ?? 0,
      icon: <CardIcon credential={definition.key} />,
    })),
    ...(excluded > 0 ? [{ value: EXCLUDED, label: t('inspect_filter_excluded'), count: excluded }] : []),
  ];

  const accountOptions: FilterOption[] = [
    { value: '', label: t('inspect_account_all'), count: transactions.length },
    ...[...accounts].map(([key, { tx, count }]) => ({
      value: key,
      label: tx.account || (bankOf(tx) ? bankName(bankOf(tx)!) : (tx.bank ?? '—')),
      count,
      icon: bankOf(tx)?.logo_url ? <BankLogo bank={bankOf(tx)} /> : undefined,
    })),
  ];

  return (
        <>
          <p>{t('inspect_explanation')}</p>
          <p className="privacy-note">{t('inspect_summary', { total, counted: total - excluded, excluded })}</p>

          {accounts.size > 1 && (
            <IconFilter
              title={t('inspect_account')}
              options={accountOptions}
              value={chosenAccount ?? ''}
              onChange={(value) => show({ card, attribute, excluded: excludedOnly }, value || undefined)}
            />
          )}
          <IconFilter
            title={t('inspect_filter')}
            options={options}
            value={excludedOnly ? EXCLUDED : (card ?? '')}
            onChange={(value) => show(value === EXCLUDED ? { excluded: true } : { card: value || undefined })}
          />

          {selected && (
            <section className="selected-card" aria-label={translate(selected.name, i18n.language)}>
              <div className="card-title">
                <CardIcon credential={selected.key} />
                <div>
                  <h2>{translate(selected.name, i18n.language)}</h2>
                  <p>{t('inspect_card_explanation')}</p>
                </div>
              </div>
              <ul className="attribute-filter">
                {selected.attributes
                  .filter((a) => counts.has(`${selected.key}.${a.id}`))
                  .map((a) => (
                    <li key={a.id}>
                      <button
                        type="button"
                        aria-pressed={attribute === a.id}
                        onClick={() => show({ card: selected.key, attribute: attribute === a.id ? undefined : a.id })}
                      >
                        <span className="attribute-name">{translate(a.name, i18n.language)}</span>
                        <span className="attribute-count">{t('review_transactions', { count: counts.get(`${selected.key}.${a.id}`) })}</span>
                        {selectedValues?.[a.id] !== undefined && (
                          <span className="attribute-value">
                            {t('inspect_per_month', { amount: formatAttribute(a, a.id, selectedValues[a.id]) })}
                          </span>
                        )}
                      </button>
                    </li>
                  ))}
              </ul>
              <Link className="card-transactions" to={`/${i18n.language}/review#card-${selected.key}`}>
                <CardsIcon /> {t('inspect_to_card')}
              </Link>
            </section>
          )}

          <label className="inspect-search">
            {t('inspect_search')}
            <input
              type="search"
              value={query}
              placeholder={t('inspect_search_placeholder')}
              onChange={(e) => { setQuery(e.target.value); setLimit(PAGE_SIZE); }}
              // the tab sits inside the form that adds the cards: Enter must
              // not submit it
              onKeyDown={(e) => { if (e.key === 'Enter') e.preventDefault(); }}
            />
          </label>

          {matching.length === 0 ? (
            <p>{t('inspect_none')}</p>
          ) : (
            <>
              {months.map(({ month, transactions: inMonth }) => (
                <section key={month} className="transaction-month">
                  <h2>{formatMonth(month)}</h2>
                  <ul className="transaction-list">
                    {inMonth.map((tx, i) => {
                      const definition = definitions?.credentials.find((c) => c.key === tx.credential);
                      const name = tx.category ? categoryName(tx, definitions, i18n.language) : t('inspect_no_category');
                      const cardName = translate(definition?.name, i18n.language) ?? tx.credential;
                      return (
                        <li key={i} className={`transaction ${tx.excluded ? 'excluded' : ''}`}>
                          <CardIcon credential={tx.excluded ? undefined : tx.credential} />
                          <div className="transaction-body">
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
                              {tx.excluded || !tx.credential ? (
                                <>
                                  <span className="category" title={tx.category}>{name}</span>
                                  <span className="transaction-outcome">{t(`inspect_excluded_${tx.excluded}`)}</span>
                                </>
                              ) : (
                                // from the transaction to its category and card
                                <button
                                  type="button"
                                  className="category"
                                  title={tx.category}
                                  aria-label={t('inspect_show_category', { card: cardName, category: name })}
                                  onClick={() => { show({ card: tx.credential, attribute: tx.attribute }); window.scrollTo?.(0, 0); }}
                                >
                                  {cardName} › {name}
                                </button>
                              )}
                              {tx.category && tx.confidence !== undefined && (
                                <span className="confidence">{t('inspect_confidence', { percent: Math.round(tx.confidence * 100) })}</span>
                              )}
                            </div>
                          </div>
                        </li>
                      );
                    })}
                  </ul>
                </section>
              ))}
              <p className="privacy-note">{t('inspect_showing', { shown, matching: matching.length })}</p>
              {shown < matching.length && (
                <button type="button" className="secondary" onClick={() => setLimit(limit + PAGE_SIZE)}>
                  {t('inspect_more')}
                </button>
              )}
            </>
          )}
        </>
  );
}
