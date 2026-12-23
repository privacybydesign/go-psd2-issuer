import { useEffect, useMemo, useState } from 'react';
import { Link, useLocation, useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { ApiError, getStatus, getTransactions, issue } from '../api';
import { Alert, AttributeTable, CardsIcon, CredentialTitle, FailedBanksAlert, Page, TransactionsIcon, useDefinitions } from '../components';
import { TransactionsPanel } from './Inspect';
import { BankStatus, ClassifiedTransaction, Credential, StatusResponse } from '../types';

// ReviewPage shows the result on two tabs: the cards with their values, all
// of which are added to the Yivi app, and (when the user chose to inspect)
// the transactions behind them. Every card and amount leads to its
// transactions, and every transaction back to its card. The transactions tab
// is the /inspect route.
export default function ReviewPage({ tab = 'cards' }: { tab?: 'cards' | 'transactions' }) {
  const navigate = useNavigate();
  const location = useLocation();
  const { t, i18n } = useTranslation();
  const [credentials, setCredentials] = useState<Credential[] | undefined>(
    (location.state as StatusResponse | null)?.credentials,
  );
  const [banks, setBanks] = useState<BankStatus[] | undefined>((location.state as StatusResponse | null)?.banks);
  const [inspect, setInspect] = useState((location.state as StatusResponse | null)?.inspect ?? false);
  const [transactions, setTransactions] = useState<ClassifiedTransaction[] | undefined>();
  const [transactionBanks, setTransactionBanks] = useState<BankStatus[]>([]);
  const [loaded, setLoaded] = useState(!!credentials);
  const { definitions, error: definitionsError } = useDefinitions();
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState<string | undefined>();
  const [errorMessage, setErrorMessage] = useState<string | undefined>();

  // after a page reload the credentials are fetched again
  useEffect(() => {
    if (credentials) return;
    getStatus()
      .then((response) => {
        if (response.status === 'ready' && response.credentials) {
          setCredentials(response.credentials);
          setBanks(response.banks);
          setInspect(response.inspect ?? false);
          setLoaded(true);
        } else {
          navigate(`/${i18n.language}/progress`, { replace: true });
        }
      })
      .catch((err) => navigate(`/${i18n.language}/error?code=${err instanceof ApiError ? err.code : 'error_default'}`, { replace: true }));
  }, [credentials, navigate, i18n.language]);

  const fail = (err: unknown) =>
    navigate(`/${i18n.language}/error?code=${err instanceof ApiError ? err.code : 'error_default'}`, { replace: true });

  // the transactions tab only exists when the user asked for it
  useEffect(() => {
    if (loaded && !inspect && tab === 'transactions') {
      navigate(`/${i18n.language}/error?code=error_not_inspectable`, { replace: true });
    }
  }, [loaded, inspect, tab, navigate, i18n.language]);

  // the transactions, also for how many are behind every amount
  const onTransactions = tab === 'transactions';
  useEffect(() => {
    if (!inspect && !onTransactions) return;
    if (transactions) return;
    let active = true;
    getTransactions()
      .then((response) => {
        if (!active) return;
        setTransactionBanks(response.banks ?? []);
        setTransactions(response.transactions);
      })
      // the cards are still shown without the links
      .catch((err) => active && onTransactions && (err instanceof ApiError && err.code === 'error_not_ready'
        ? navigate(`/${i18n.language}/progress`, { replace: true })
        : fail(err)));
    return () => {
      active = false;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [inspect, onTransactions, transactions]);

  // coming back from the transactions of a card: show that card
  const hasCards = !!credentials && !!definitions;
  useEffect(() => {
    if (hasCards && location.hash) {
      document.getElementById(location.hash.slice(1))?.scrollIntoView?.();
    }
  }, [hasCards, location.hash, tab]);

  // one card per credential, in the order of the definitions; bank accounts
  // share a key and each get their own card
  const cards = useMemo(
    () =>
      (definitions?.credentials ?? []).flatMap((definition) =>
        (credentials ?? [])
          .filter((credential) => credential.key === definition.key)
          .map((credential, i) => ({ key: definition.key, definition, credential, first: i === 0 })),
      ),
    [credentials, definitions],
  );
  const keys = useMemo(() => [...new Set(cards.map((card) => card.key))], [cards]);

  // how many transactions count on each card and attribute
  const counts = useMemo(() => {
    const perAttribute = new Map<string, number>();
    for (const tx of transactions ?? []) {
      if (tx.excluded || !tx.credential) continue;
      perAttribute.set(tx.credential, (perAttribute.get(tx.credential) ?? 0) + 1);
      const key = `${tx.credential}.${tx.attribute}`;
      perAttribute.set(key, (perAttribute.get(key) ?? 0) + 1);
    }
    return perAttribute;
  }, [transactions]);

  const add = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setErrorMessage(undefined);
    setMessage(undefined);
    try {
      const res = await issue(keys);
      const yivi = await import('@privacybydesign/yivi-frontend');
      const issuance = yivi.newPopup({
        language: i18n.language as 'nl' | 'en',
        session: {
          url: res.irma_server_url,
          start: {
            method: 'POST',
            headers: { 'Content-Type': 'text/plain' },
            body: res.jwt,
          },
          result: false,
        },
      });
      await issuance.start();
      setMessage(t('add_success'));
      navigate(`/${i18n.language}/done`);
    } catch (err) {
      if (err === 'Aborted') {
        setErrorMessage(t('add_cancel'));
      } else if (err instanceof ApiError) {
        setErrorMessage(t(err.code));
      } else {
        setErrorMessage(t('add_error'));
      }
    } finally {
      setBusy(false);
    }
  };

  const inspectUrl = (card?: string, attribute?: string) => {
    const params = new URLSearchParams();
    if (card) params.set('card', card);
    if (attribute) params.set('attribute', attribute);
    const query = params.toString();
    return `/${i18n.language}/inspect${query ? `?${query}` : ''}`;
  };

  return (
    <form onSubmit={add} style={{ height: '100%' }}>
      <Page
        title={t('review_header')}
        footer={<><div></div><button id="submit-button" type="submit" disabled={busy || cards.length === 0}>{t('review_add')}</button></>}
      >
        {message && <Alert kind="success">{message}</Alert>}
        {errorMessage && <Alert kind="danger">{errorMessage}</Alert>}
        {definitionsError !== undefined && <Alert kind="danger">{t('definitions_error')}</Alert>}
        <FailedBanksAlert banks={banks} />
        {inspect && (
          <nav className="tabs" aria-label={t('review_tabs')}>
            <Link to={`/${i18n.language}/review`} aria-current={tab === 'cards' ? 'page' : undefined}>
              <CardsIcon /> {t('review_tab_cards')} <span className="count">{cards.length}</span>
            </Link>
            <Link to={inspectUrl()} id="inspect-link" aria-current={tab === 'transactions' ? 'page' : undefined}>
              <TransactionsIcon /> {t('review_tab_transactions')} {transactions && <span className="count">{transactions.length}</span>}
            </Link>
          </nav>
        )}
        {tab === 'transactions' ? (
          transactions && (
            <TransactionsPanel
              transactions={transactions}
              banks={transactionBanks}
              credentials={credentials ?? []}
              definitions={definitions}
            />
          )
        ) : (
          <>
            <p>{t('review_explanation')}</p>
            {inspect && <p>{t('review_inspect_explanation')}</p>}
            <ul className="credential-list">
              {definitions && cards.map(({ key, definition, credential, first }, i) => (
                <li key={i} id={first ? `card-${key}` : undefined} className="credential-card">
                  <CredentialTitle definition={definition} />
                  <AttributeTable
                    credential={credential}
                    definitions={definitions}
                    transactionsOf={(attribute) => ({ count: counts.get(`${key}.${attribute}`) ?? 0, to: inspectUrl(key, attribute) })}
                  />
                  {(counts.get(key) ?? 0) > 0 && (
                    <Link className="card-transactions" to={inspectUrl(key)}>
                      <TransactionsIcon /> {t('review_card_transactions', { count: counts.get(key) })}
                    </Link>
                  )}
                </li>
              ))}
            </ul>
          </>
        )}
      </Page>
    </form>
  );
}
