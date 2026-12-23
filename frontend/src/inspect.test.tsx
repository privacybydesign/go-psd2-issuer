import { describe, it, expect, beforeAll, beforeEach, vi } from 'vitest';
import { fireEvent, render, screen, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import ReviewPage from './pages/Review';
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

const renderInspectPage = (url = '/en/inspect') =>
  render(
    <MemoryRouter initialEntries={[url]}>
      <Routes>
        <Route path="/en/inspect" element={<ReviewPage tab="transactions" />} />
        <Route path="/en/review" element={<ReviewPage />} />
        <Route path="/en/progress" element={<p>progress page</p>} />
        <Route path="/en/error" element={<p>error page</p>} />
      </Routes>
    </MemoryRouter>,
  );

describe('the transactions tab', () => {
  beforeAll(async () => {
    await i18n.changeLanguage('en');
  });

  beforeEach(() => {
    vi.resetAllMocks();
    vi.mocked(api.getDefinitions).mockResolvedValue(definitions);
    vi.mocked(api.getStatus).mockResolvedValue({
      status: 'ready',
      inspect: true,
      credentials: [
        { key: 'income', attributes: { salary: '3220' } },
        { key: 'housing', attributes: { rent: '-1050' } },
      ],
    });
    vi.mocked(api.getTransactions).mockResolvedValue({ transactions, banks: [{ id: 0, provider: 'RABONL2U', name: 'Rabobank', logo_url: 'https://example.org/rabo.svg', status: 'ready' }] });
  });

  it('shows every transaction with its category and the card it counts on', async () => {
    renderInspectPage();

    const salary = (await screen.findByText('Employer Ltd')).closest('li')!;
    expect(await within(salary).findByRole('button', { name: 'Show the transactions of Income, Salary' })).toHaveTextContent('Income › Salary');
    expect(within(salary).getByText('97% certain')).toBeInTheDocument();
    // the icon of the card it counts on
    expect(salary.querySelector('img.card-icon')).toHaveAttribute('src', '/images/cards/income.png');
    // the bank by its name and logo; a bank without a name by its key
    expect(within(salary).getByText(/Rabobank · NL02RABO0123456789/)).toBeInTheDocument();
    expect(salary.querySelector('img.bank-logo')).toHaveAttribute('src', 'https://example.org/rabo.svg');

    // a transfer between the user's own banks, at the other bank, on no card
    const transfer = screen.getByText('J. Jansen').closest('li')!;
    expect(within(transfer).getByText('other.private_transfer')).toBeInTheDocument();
    expect(within(transfer).getByText('Not counted: transfer between your own banks')).toBeInTheDocument();
    expect(within(transfer).getByText(/ABNANL2A/)).toBeInTheDocument();
    expect(transfer.querySelector('img.card-icon')).toBeNull();

    expect(screen.getByText('3 transactions, 2 counted on a card and 1 not counted.')).toBeInTheDocument();
    // grouped per month
    expect(screen.getByRole('heading', { name: 'September 2026' })).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'August 2026' })).toBeInTheDocument();
  });

  it('filters on a card, on not counted and on text', async () => {
    renderInspectPage();
    await screen.findByText('Employer Ltd');

    const choose = (name: RegExp) => {
      fireEvent.click(screen.getByRole('button', { name: /^Show (All transactions|Housing|Not counted)/ }));
      fireEvent.click(screen.getByRole('option', { name }));
    };
    choose(/^Housing\s*1$/);
    expect(screen.queryByRole('listbox')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: /^Show (All transactions|Housing|Not counted)/ }).querySelector('img.card-icon')).toHaveAttribute('src', '/images/cards/housing.png');
    expect(screen.getByText('Landlord')).toBeInTheDocument();
    expect(screen.queryByText('Employer Ltd')).not.toBeInTheDocument();

    choose(/^Not counted\s*1$/);
    expect(screen.getByText('J. Jansen')).toBeInTheDocument();
    expect(screen.queryByText('Landlord')).not.toBeInTheDocument();

    choose(/^All transactions\s*3$/);
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'salary' } });
    expect(screen.getByText('Employer Ltd')).toBeInTheDocument();
    expect(screen.queryByText('J. Jansen')).not.toBeInTheDocument();

    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'nothing like this' } });
    expect(screen.getByText('No transactions match.')).toBeInTheDocument();
  });

  it('shows the transactions behind a card, with its amounts, and leads back to the card', async () => {
    renderInspectPage('/en/inspect?card=housing&attribute=rent');

    expect(await screen.findByText('Landlord')).toBeInTheDocument();
    expect(screen.queryByText('Employer Ltd')).not.toBeInTheDocument();
    const card = await screen.findByRole('region', { name: 'Housing' });
    const rent = within(card).getByRole('button', { name: /Rent/ });
    expect(rent).toHaveAttribute('aria-pressed', 'true');
    expect(rent).toHaveTextContent('1 transaction');
    expect(await within(card).findByText(/1[.,]050.* per month/)).toBeInTheDocument();

    fireEvent.click(within(card).getByRole('link', { name: 'See this card' }));
    // the cards tab of the same screen
    expect(await screen.findAllByRole('link', { name: 'See the transaction for this card' })).toHaveLength(2);
    expect(screen.getByRole('link', { name: /^Cards/ })).toHaveAttribute('aria-current', 'page');
    fireEvent.click(screen.getByRole('link', { name: /^Transactions/ }));
    expect(await screen.findByText('Employer Ltd')).toBeInTheDocument();
  });

  it('filters on a bank account when there are several', async () => {
    renderInspectPage();
    await screen.findByText('Employer Ltd');

    fireEvent.click(screen.getByRole('button', { name: /^Bank account All bank accounts\s*3$/ }));
    // an account by its IBAN, an account without one by its bank
    expect(screen.getByRole('option', { name: /^Rabobank\s*1$/ })).toBeInTheDocument();
    expect(screen.getByRole('option', { name: /^ABNANL2A\s*1$/ })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('option', { name: /^NL02RABO0123456789\s*1$/ }));

    expect(screen.getByText('Employer Ltd')).toBeInTheDocument();
    expect(screen.queryByText('Landlord')).not.toBeInTheDocument();
    expect(screen.queryByText('J. Jansen')).not.toBeInTheDocument();
    // the counts and the cards follow the account
    expect(screen.getByText('1 transactions, 1 counted on a card and 0 not counted.')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /^Show All transactions\s*1$/ }));
    expect(screen.queryByRole('option', { name: /^Housing/ })).not.toBeInTheDocument();
    // choosing a card keeps the account
    fireEvent.click(screen.getByRole('option', { name: /^Income\s*1$/ }));
    expect(screen.getByRole('button', { name: /^Bank account NL02RABO0123456789/ })).toBeInTheDocument();
  });

  it('shows no bank account filter for a single account', async () => {
    vi.mocked(api.getTransactions).mockResolvedValue({ transactions: [transactions[0]] });
    renderInspectPage();
    await screen.findByText('Employer Ltd');
    expect(screen.queryByRole('button', { name: /^Bank account/ })).not.toBeInTheDocument();
  });

  it('does not submit the form that adds the cards when Enter is pressed in the search box', async () => {
    renderInspectPage();
    await screen.findByText('Employer Ltd');
    const search = screen.getByRole('searchbox');
    // the tab sits inside that form
    expect(search.closest('form')).not.toBeNull();

    fireEvent.change(search, { target: { value: 'salary' } });
    // a browser submits the form on Enter unless the key press is cancelled:
    // fireEvent returns false when it was
    expect(fireEvent.keyDown(search, { key: 'Enter' })).toBe(false);
    expect(fireEvent.keyDown(search, { key: 'a' })).toBe(true);
    expect(screen.getByText('Employer Ltd')).toBeInTheDocument();
    expect(api.issue).not.toHaveBeenCalled();
  });

  it('leads from a transaction to its category and card', async () => {
    renderInspectPage();
    fireEvent.click(await screen.findByRole('button', { name: 'Show the transactions of Income, Salary' }));

    expect(screen.getByRole('region', { name: 'Income' })).toBeInTheDocument();
    expect(screen.getByText('Employer Ltd')).toBeInTheDocument();
    expect(screen.queryByText('Landlord')).not.toBeInTheDocument();
    expect(screen.queryByText('J. Jansen')).not.toBeInTheDocument();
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
