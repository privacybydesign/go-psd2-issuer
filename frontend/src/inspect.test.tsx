import { describe, it, expect, beforeAll, beforeEach, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import InspectPage from './pages/Inspect';
import BanksPage from './pages/Banks';
import { ClassifiedTransaction, Definitions } from './types';
import * as api from './api';
import i18n from './i18n';

vi.mock('./api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./api')>()),
  getStatus: vi.fn(),
  finishConnecting: vi.fn(),
  getTransactions: vi.fn(),
  getDefinitions: vi.fn(),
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
      attributes: [{ id: 'salary', e1: 'income.salary', name: text('Salary'), description: text('') }],
    },
    {
      key: 'housing',
      e1_group: 'housing',
      name: text('Housing'),
      description: text(''),
      attributes: [{ id: 'rent', e1: 'housing.rent', name: text('Rent'), description: text('') }],
    },
  ],
};

const transactions: ClassifiedTransaction[] = [
  { date: '2026-09-25', amount: 3215.4, currency: 'EUR', counterpart: 'Employer Ltd', bank: 'RABONL2U', account: 'NL02RABO0123456789', category: 'income.salary', confidence: 0.97, credential: 'income', attribute: 'salary' },
  { date: '2026-09-01', amount: -1050, currency: 'EUR', counterpart: 'Landlord', bank: 'RABONL2U', category: 'housing.rent', confidence: 0.9, credential: 'housing', attribute: 'rent' },
  { date: '2026-08-27', amount: 250, currency: 'EUR', counterpart: 'J. Jansen', bank: 'ABNANL2A', category: 'other.private_transfer', confidence: 0.8, excluded: 'own_transfer' },
];

const renderInspectPage = () =>
  render(
    <MemoryRouter initialEntries={['/en/inspect']}>
      <Routes>
        <Route path="/en/inspect" element={<InspectPage />} />
        <Route path="/en/review" element={<p>review page</p>} />
        <Route path="/en/progress" element={<p>progress page</p>} />
        <Route path="/en/error" element={<p>error page</p>} />
      </Routes>
    </MemoryRouter>,
  );

describe('InspectPage', () => {
  beforeAll(async () => {
    await i18n.changeLanguage('en');
  });

  beforeEach(() => {
    vi.resetAllMocks();
    vi.mocked(api.getDefinitions).mockResolvedValue(definitions);
    vi.mocked(api.getTransactions).mockResolvedValue({ transactions, banks: [{ id: 0, provider: 'RABONL2U', name: 'Rabobank', logo_url: 'https://example.org/rabo.svg', status: 'ready' }] });
  });

  it('shows every transaction with its category and where it counts', async () => {
    renderInspectPage();

    const salary = (await screen.findByText('Employer Ltd')).closest('li')!;
    expect(await within(salary).findByText('Salary')).toBeInTheDocument();
    expect(within(salary).getByText('97% certain')).toBeInTheDocument();
    expect(within(salary).getByText('Counted on Income')).toBeInTheDocument();
    // the bank by its name and logo; a bank without a name by its key
    expect(within(salary).getByText(/Rabobank · NL02RABO0123456789/)).toBeInTheDocument();
    expect(salary.querySelector('img.bank-logo')).toHaveAttribute('src', 'https://example.org/rabo.svg');

    // a transfer between the user's own banks, at the other bank
    const transfer = screen.getByText('J. Jansen').closest('li')!;
    expect(within(transfer).getByText('other.private_transfer')).toBeInTheDocument();
    expect(within(transfer).getByText('Not counted: transfer between your own banks')).toBeInTheDocument();
    expect(within(transfer).getByText(/ABNANL2A/)).toBeInTheDocument();

    expect(screen.getByText('3 transactions, 2 counted on a card and 1 not counted.')).toBeInTheDocument();
  });

  it('filters on a card, on not counted and on text', async () => {
    renderInspectPage();
    await screen.findByText('Employer Ltd');
    const filter = screen.getByRole('combobox');

    fireEvent.change(filter, { target: { value: 'housing' } });
    expect(screen.getByText('Landlord')).toBeInTheDocument();
    expect(screen.queryByText('Employer Ltd')).not.toBeInTheDocument();

    fireEvent.change(filter, { target: { value: 'excluded' } });
    expect(screen.getByText('J. Jansen')).toBeInTheDocument();
    expect(screen.queryByText('Landlord')).not.toBeInTheDocument();

    fireEvent.change(filter, { target: { value: 'all' } });
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'salary' } });
    expect(screen.getByText('Employer Ltd')).toBeInTheDocument();
    expect(screen.queryByText('J. Jansen')).not.toBeInTheDocument();

    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'nothing like this' } });
    expect(screen.getByText('No transactions match.')).toBeInTheDocument();
  });

  it('shows the first transactions and more on request', async () => {
    const many = Array.from({ length: 150 }, (_, i) => ({ ...transactions[0], counterpart: `Shop ${i}` }));
    vi.mocked(api.getTransactions).mockResolvedValue({ transactions: many });
    renderInspectPage();

    expect(await screen.findByText('100 of 150 shown')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Show more' }));
    expect(screen.getByText('150 of 150 shown')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Show more' })).not.toBeInTheDocument();
  });

  it('shows an error when the transactions were not kept', async () => {
    vi.mocked(api.getTransactions).mockRejectedValue(new api.ApiError('error_not_inspectable'));
    renderInspectPage();
    expect(await screen.findByText('error page')).toBeInTheDocument();
  });
});

describe('choosing to inspect', () => {
  beforeAll(async () => {
    await i18n.changeLanguage('en');
  });

  beforeEach(() => {
    vi.resetAllMocks();
    vi.mocked(api.getStatus).mockResolvedValue({ status: 'awaiting_consent', banks: [{ id: 0, provider: 'RABONL2U', status: 'pending' }] });
    vi.mocked(api.finishConnecting).mockResolvedValue({ status: 'awaiting_transactions' });
  });

  const renderBanksPage = () =>
    render(
      <MemoryRouter initialEntries={['/en/banks']}>
        <Routes>
          <Route path="/en/banks" element={<BanksPage />} />
          <Route path="/en/progress" element={<p>progress page</p>} />
        </Routes>
      </MemoryRouter>,
    );

  it('keeps no transactions unless the user asks', async () => {
    renderBanksPage();
    await screen.findByText('RABONL2U');
    expect(screen.getByRole('checkbox')).not.toBeChecked();
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
    expect(await screen.findByText('progress page')).toBeInTheDocument();
    expect(api.finishConnecting).toHaveBeenCalledWith(false);
  });

  it('passes the choice to inspect on', async () => {
    renderBanksPage();
    await screen.findByText('RABONL2U');
    fireEvent.click(screen.getByRole('checkbox', { name: /Let me see how my transactions are categorized/ }));
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
    expect(await screen.findByText('progress page')).toBeInTheDocument();
    expect(api.finishConnecting).toHaveBeenCalledWith(true);
  });
});
