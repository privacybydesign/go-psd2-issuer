import { describe, it, expect, beforeAll, beforeEach, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import ReviewPage from './pages/Review';
import { Definitions, StatusResponse } from './types';
import * as api from './api';
import i18n from './i18n';

vi.mock('./api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./api')>()),
  getStatus: vi.fn(),
  getTransactions: vi.fn(),
  getDefinitions: vi.fn(),
  issue: vi.fn(),
}));

const text = (en: string) => ({ en, nl: en });

const definitions: Definitions = {
  period_attributes: [],
  credentials: [
    {
      key: 'income',
      e1_group: 'income',
      name: text('Income'),
      description: text(''),
      attributes: [
        { id: 'salary', e1: 'income.salary', name: text('Salary'), description: text('') },
        { id: 'pension', e1: 'income.pension', name: text('Pension'), description: text('') },
      ],
    },
    {
      key: 'housing',
      e1_group: 'housing',
      name: text('Housing'),
      description: text(''),
      attributes: [{ id: 'rent', e1: 'housing.rent', name: text('Rent'), description: text('') }],
    },
    {
      key: 'bankaccount',
      name: text('Bank account'),
      description: text(''),
      attributes: [{ id: 'iban', name: text('IBAN'), description: text('') }],
    },
  ],
};

const status: StatusResponse = {
  status: 'ready',
  inspect: true,
  credentials: [
    { key: 'income', attributes: { salary: '3220', pension: '0' } },
    { key: 'housing', attributes: { rent: '0' } },
    { key: 'bankaccount', attributes: { iban: 'NL02RABO0123456789' } },
    { key: 'bankaccount', attributes: { iban: 'NL91ABNA0417164300' } },
  ],
};

const tx = { date: '2026-09-25', amount: 3215.4, currency: 'EUR', category: 'income.salary', confidence: 0.97, credential: 'income', attribute: 'salary' };

function Where() {
  const location = useLocation();
  return <p>inspect page {location.search}</p>;
}

const renderReviewPage = () =>
  render(
    <MemoryRouter initialEntries={['/en/review']}>
      <Routes>
        <Route path="/en/review" element={<ReviewPage />} />
        <Route path="/en/inspect" element={<Where />} />
      </Routes>
    </MemoryRouter>,
  );

describe('ReviewPage', () => {
  beforeAll(async () => {
    await i18n.changeLanguage('en');
  });

  beforeEach(() => {
    vi.resetAllMocks();
    vi.mocked(api.getDefinitions).mockResolvedValue(definitions);
    vi.mocked(api.getStatus).mockResolvedValue(status);
    vi.mocked(api.getTransactions).mockResolvedValue({ transactions: [tx, { ...tx, date: '2026-08-25' }] });
    vi.mocked(api.issue).mockRejectedValue(new api.ApiError('error_default'));
  });

  it('shows every card with its icon and adds all of them, without a choice', async () => {
    renderReviewPage();

    const income = (await screen.findByRole('heading', { name: 'Income' })).closest('li')!;
    expect(income.querySelector('img.card-icon')).toHaveAttribute('src', '/images/cards/income.png');
    expect(screen.getByRole('heading', { name: 'Housing' })).toBeInTheDocument();
    expect(screen.queryByRole('checkbox')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: i18n.t('review_add') }));
    await vi.waitFor(() => expect(api.issue).toHaveBeenCalledWith(['income', 'housing', 'bankaccount']));
  });

  it('shows every bank account as a card of its own', async () => {
    renderReviewPage();

    const accounts = await screen.findAllByRole('heading', { name: 'Bank account' });
    expect(accounts).toHaveLength(2);
    expect(within(accounts[0].closest('li')!).getByText('NL02RABO0123456789')).toBeInTheDocument();
    expect(within(accounts[0].closest('li')!).queryByText('NL91ABNA0417164300')).not.toBeInTheDocument();
    expect(within(accounts[1].closest('li')!).getByText('NL91ABNA0417164300')).toBeInTheDocument();
  });

  it('leads from an amount to the transactions behind it', async () => {
    renderReviewPage();

    const income = (await screen.findByRole('heading', { name: 'Income' })).closest('li')!;
    expect(await within(income).findByRole('link', { name: 'See the 2 transactions for this card' })).toBeInTheDocument();
    // only amounts with transactions link to them
    expect(within(income).getAllByRole('link', { name: /^\d+ transactions?$/ })).toHaveLength(1);
    const housing = screen.getByRole('heading', { name: 'Housing' }).closest('li')!;
    expect(within(housing).queryByRole('link')).not.toBeInTheDocument();

    fireEvent.click(within(income).getByRole('link', { name: '2 transactions' }));
    expect(await screen.findByText('inspect page ?card=income&attribute=salary')).toBeInTheDocument();
  });

  it('shows no links to transactions when they were not kept', async () => {
    vi.mocked(api.getStatus).mockResolvedValue({ ...status, inspect: false });
    renderReviewPage();

    await screen.findByRole('heading', { name: 'Income' });
    expect(screen.queryByRole('link')).not.toBeInTheDocument();
    expect(api.getTransactions).not.toHaveBeenCalled();
  });
});
