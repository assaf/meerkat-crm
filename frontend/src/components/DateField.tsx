import { useState } from 'react';
import { IconButton, InputAdornment, Popover, TextField, type TextFieldProps } from '@mui/material';
import CalendarMonthIcon from '@mui/icons-material/CalendarMonth';
import { LocalizationProvider } from '@mui/x-date-pickers/LocalizationProvider';
import { AdapterDateFns } from '@mui/x-date-pickers/AdapterDateFns';
import { DateCalendar } from '@mui/x-date-pickers/DateCalendar';
import { format, parseISO, type Locale } from 'date-fns';
import { de, enGB, enUS, es, fr, it, zhCN } from 'date-fns/locale';
import { useTranslation } from 'react-i18next';
import { useDateFormat } from '../DateFormatProvider';

const calendarLocales: Record<string, Locale> = { de, es, fr, it, zh: zhCN };

type DateFieldProps = Pick<
  TextFieldProps,
  'label' | 'required' | 'error' | 'helperText' | 'size' | 'fullWidth' | 'sx'
> & {
  /** The date as the user types it, in their date format. */
  value: string;
  onChange: (value: string) => void;
  /** Month precision: the calendar picks a year and a month, and typing is not auto-formatted. */
  partial?: boolean;
};

/**
 * A date text field with a calendar button. Picking from the calendar writes the
 * same string that typing the date would, so callers parse and validate as before.
 */
export default function DateField({ value, onChange, partial = false, ...textFieldProps }: DateFieldProps) {
  const { t, i18n } = useTranslation();
  const { dateFormat, formatDate, parseDateInput, parsePartialDateInput, autoFormatDateInput, getDatePlaceholder } =
    useDateFormat();
  const [anchorEl, setAnchorEl] = useState<HTMLElement | null>(null);

  // parseISO reads a year or a year and month as the first day of that period
  const iso = partial ? parsePartialDateInput(value) : parseDateInput(value);
  const locale = calendarLocales[i18n.language.split('-')[0]] ?? (dateFormat === 'us' ? enUS : enGB);

  return (
    <>
      <TextField
        {...textFieldProps}
        value={value}
        onChange={(e) => onChange(partial ? e.target.value : autoFormatDateInput(e.target.value, value))}
        placeholder={partial ? undefined : getDatePlaceholder()}
        slotProps={{
          input: {
            endAdornment: (
              <InputAdornment position="end">
                <IconButton
                  size="small"
                  edge="end"
                  aria-label={t('common.chooseDate')}
                  onClick={(e) => setAnchorEl(e.currentTarget)}
                >
                  <CalendarMonthIcon fontSize="small" />
                </IconButton>
              </InputAdornment>
            ),
          },
        }}
      />
      <Popover
        open={!!anchorEl}
        anchorEl={anchorEl}
        onClose={() => setAnchorEl(null)}
        anchorOrigin={{ vertical: 'bottom', horizontal: 'right' }}
        transformOrigin={{ vertical: 'top', horizontal: 'right' }}
      >
        <LocalizationProvider dateAdapter={AdapterDateFns} adapterLocale={locale}>
          <DateCalendar
            value={iso ? parseISO(iso) : null}
            views={partial ? ['year', 'month'] : undefined}
            openTo={partial ? 'month' : undefined}
            onChange={(date, selectionState) => {
              if (!date || selectionState === 'partial') return;
              onChange(formatDate(format(date, partial ? 'yyyy-MM' : 'yyyy-MM-dd')));
              setAnchorEl(null);
            }}
          />
        </LocalizationProvider>
      </Popover>
    </>
  );
}
