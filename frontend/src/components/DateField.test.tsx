import { test, expect, vi, beforeEach, afterEach } from 'vitest';
import { configure, render, screen, fireEvent, waitFor, cleanup } from '@testing-library/react';
import { I18nextProvider } from 'react-i18next';
import i18n from '../i18n/config';
import { DateFormatProvider } from '../DateFormatProvider';
import DateField from './DateField';

vi.setConfig({ testTimeout: 30000 });
configure({ asyncUtilTimeout: 10000 });

beforeEach(() => {
  localStorage.setItem('dateFormat', 'us');
});

afterEach(() => cleanup());

function renderField(props: Partial<React.ComponentProps<typeof DateField>> = {}) {
  const onChange = vi.fn();
  render(
    <I18nextProvider i18n={i18n}>
      <DateFormatProvider>
        <DateField label="Date" value="12/25/2026" onChange={onChange} {...props} />
      </DateFormatProvider>
    </I18nextProvider>
  );
  return onChange;
}

test('typing a date auto-formats like the previous text fields', () => {
  const onChange = renderField();
  fireEvent.change(screen.getByRole('textbox', { name: /^Date/ }), { target: { value: '12252027' } });
  expect(onChange).toHaveBeenCalledWith('12/25/2027');
});

test('picking a day from the calendar writes the display-format date', async () => {
  const onChange = renderField();
  fireEvent.click(screen.getByRole('button', { name: /choose date/i }));
  await waitFor(() => expect(screen.queryAllByRole('gridcell').length).toBeGreaterThan(0));
  const day = screen.getAllByRole('gridcell').find((c) => c.textContent === '15');
  expect(day).toBeTruthy();
  fireEvent.click(day!);
  await waitFor(() => expect(onChange).toHaveBeenCalledWith('12/15/2026'));
});

test('clear button empties the field', () => {
  const onChange = renderField();
  fireEvent.click(screen.getByRole('button', { name: /clear date/i }));
  expect(onChange).toHaveBeenCalledWith('');
});

test('partial mode picks month, stores YYYY-MM', async () => {
  const onChange = renderField({ partial: true, value: '03/2026' });
  fireEvent.click(screen.getByRole('button', { name: /choose date/i }));
  await waitFor(() => expect(screen.queryAllByRole('gridcell').length).toBeGreaterThan(0));
  // March 2026 -> August 2026 via the header arrows, then pick any day.
  for (let i = 0; i < 5; i++) fireEvent.click(screen.getByRole('button', { name: /next month/i }));
  const day = screen.getAllByRole('gridcell').find((c) => c.textContent === '15');
  expect(day).toBeTruthy();
  fireEvent.click(day!);
  await waitFor(() => expect(onChange).toHaveBeenCalledWith('08/2026'));
});
