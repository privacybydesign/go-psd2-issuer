import { describe, it, expect, beforeAll, beforeEach, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import IndexPage from './pages/Index';
import * as api from './api';
import i18n from './i18n';

vi.mock('./api', async (importOriginal) => ({
  ...(await importOriginal<typeof import('./api')>()),
  getStatus: vi.fn(),
  deleteSession: vi.fn(),
  getDefinitions: vi.fn(),
}));

const renderIndexPage = () =>
  render(
    <MemoryRouter initialEntries={['/en']}>
      <Routes>
        <Route path="/en" element={<IndexPage />} />
        <Route path="/en/banks" element={<p>banks page</p>} />
      </Routes>
    </MemoryRouter>,
  );

describe('IndexPage', () => {
  beforeAll(async () => {
    await i18n.changeLanguage('en');
  });

  beforeEach(() => {
    vi.resetAllMocks();
    vi.mocked(api.getDefinitions).mockResolvedValue({ period_attributes: [], credentials: [] });
  });

  it('says nothing about a session when there is none', async () => {
    vi.mocked(api.getStatus).mockRejectedValue(new api.ApiError('error_session_not_found'));
    renderIndexPage();
    await waitFor(() => expect(api.getStatus).toHaveBeenCalled());
    expect(screen.queryByRole('status')).not.toBeInTheDocument();
  });

  it('lets the user withdraw the bank connections of an unfinished session', async () => {
    vi.mocked(api.getStatus).mockResolvedValue({
      status: 'awaiting_consent',
      banks: [
        { id: 0, provider: 'RABONL2U', status: 'pending' },
        { id: 1, provider: 'ABNANL2A', status: 'pending' },
      ],
    });
    vi.mocked(api.deleteSession).mockResolvedValue(undefined);

    renderIndexPage();
    expect(await screen.findByText('You have an unfinished session with 2 connected banks.')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Remove my bank connections' }));

    await waitFor(() => expect(screen.queryByRole('status')).not.toBeInTheDocument());
    expect(api.deleteSession).toHaveBeenCalledOnce();
  });

  it('lets the user continue an unfinished session', async () => {
    vi.mocked(api.getStatus).mockResolvedValue({ status: 'awaiting_consent', banks: [{ id: 0, provider: 'RABONL2U', status: 'pending' }] });

    renderIndexPage();
    expect(await screen.findByText('You have an unfinished session with 1 connected bank.')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('link', { name: 'Continue' }));
    expect(await screen.findByText('banks page')).toBeInTheDocument();
  });
});
