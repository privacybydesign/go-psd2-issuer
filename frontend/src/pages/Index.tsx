import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { startSession, ApiError, deleteSession, getStatus } from '../api';
import { StatusResponse } from '../types';
import { FlowSteps, InfoHelper, PrivacyPolicyLink } from '../flow';
import { Alert, CardIcon, Page, translate, useDefinitions } from '../components';

export default function IndexPage() {
  const { t, i18n } = useTranslation();
  const { definitions } = useDefinitions();
  const [busy, setBusy] = useState(false);
  const [errorMessage, setErrorMessage] = useState<string | undefined>();

  // a session that was left unfinished in this browser, with its banks
  const [unfinished, setUnfinished] = useState<StatusResponse | undefined>();

  useEffect(() => {
    let active = true;
    getStatus()
      .then((response) => active && response.status !== 'failed' && response.banks?.length && setUnfinished(response))
      // no session: nothing was left behind
      .catch(() => undefined);
    return () => {
      active = false;
    };
  }, []);

  const withdraw = async () => {
    setBusy(true);
    await deleteSession().catch(() => undefined);
    setUnfinished(undefined);
    setBusy(false);
  };

  const resume = unfinished?.status === 'awaiting_consent' ? 'banks' : unfinished?.status === 'ready' ? 'review' : 'progress';

  const start = async (e: React.FormEvent) => {
    e.preventDefault();
    setBusy(true);
    setErrorMessage(undefined);
    try {
      const { url } = await startSession();
      // the AppScreen cannot be embedded, so leave the page
      window.location.assign(url);
    } catch (err) {
      setBusy(false);
      if (err instanceof ApiError && err.code === 'error_ratelimit' && err.retryAfter) {
        const time = new Date(Date.now() + err.retryAfter * 1000).toLocaleTimeString('nl-NL', { timeZone: 'Europe/Amsterdam' });
        setErrorMessage(t('error_ratelimit', { time }));
      } else {
        setErrorMessage(t(err instanceof ApiError ? err.code : 'error_default'));
      }
    }
  };

  return (
    <form onSubmit={start} style={{ height: '100%' }}>
      <Page
        title={t('index_header')}
        footer={<><div></div><button id="submit-button" type="submit" disabled={busy}>{t('index_start')}</button></>}
      >
        {errorMessage && <Alert kind="danger">{errorMessage}</Alert>}
        {unfinished && (
          <div className="unfinished" role="status">
            <p>{t('index_unfinished', { count: unfinished.banks?.length ?? 0 })}</p>
            <div className="unfinished-actions">
              <Link to={`/${i18n.language}/${resume}`} className="secondary">{t('index_unfinished_continue')}</Link>
              <button type="button" className="secondary" onClick={withdraw} disabled={busy}>{t('index_unfinished_withdraw')}</button>
            </div>
          </div>
        )}
        <p>{t('index_explanation')}</p>
        <h2 className="section-title">{t('index_how')}</h2>
        <FlowSteps />
        <h2 className="section-title">
          {t('index_cards')}
          <InfoHelper label={t('index_cards_info_label')}>
            {t('index_cards_info')} <PrivacyPolicyLink>{t('privacy_policy')}</PrivacyPolicyLink>
          </InfoHelper>
        </h2>
        {definitions && (
          <ul className="credential-names">
            {definitions.credentials.map((definition) => (
              <li key={definition.key} title={translate(definition.description, i18n.language)}>
                <CardIcon credential={definition.key} />
                {translate(definition.name, i18n.language)}
              </li>
            ))}
          </ul>
        )}
        <h2 className="section-title">{t('index_data')}</h2>
        <ul className="data-facts">
          <li>{t('index_data_bank')}</li>
          <li>{t('index_data_deleted')}</li>
          <li>{t('index_data_stop')}</li>
          <li>{t('index_data_yivi')}</li>
        </ul>
        <p className="privacy-note">
          {t('index_privacy')} <PrivacyPolicyLink>{t('privacy_policy_read')}</PrivacyPolicyLink>
        </p>
      </Page>
    </form>
  );
}
