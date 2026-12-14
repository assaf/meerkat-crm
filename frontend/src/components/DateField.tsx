import { useState } from 'react';
import { IconButton, InputAdornment, Popover, TextField } from '@mui/material';
import CalendarMonthIcon from '@mui/icons-material/CalendarMonth';
import CloseIcon from '@mui/icons-material/Close';
import { LocalizationProvider } from '@mui/x-date-pickers/LocalizationProvider';
import { AdapterDateFns } from '@mui/x-date-pickers/AdapterDateFns';
import { DateCalendar } from '@mui/x-date-pickers/DateCalendar';
import { format, isValid, parse } from 'date-fns';
import { useTranslation } from 'react-i18next';
import type { SxProps, Theme } from '@mui/material';
import { useDateFormat } from '../DateFormatProvider';

export interface DateFieldProps {
  label?: string;
  /** Parent-held date string in the user's display format (same contract as the text inputs this replaces). */
  value: string;
  onChange: (value: string) => void;
  /** Month precision (employment/relationship start-end): pick any day in the target month; value stores YYYY-MM. */
  partial?: boolean;
  required?: boolean;
  error?: boolean;
  helperText?: string;
  size?: 'small' | 'medium';
  fullWidth?: boolean;
  autoFocus?: boolean;
  sx?: SxProps<Theme>;
  /** ISO yyyy-MM-dd bounds for the calendar. */
  minDate?: string;
  maxDate?: string;
}

const toDate = (iso: string): Date | null => {
  if (!iso || iso.length !== 10) return null;
  const d = parse(iso, 'yyyy-MM-dd', new Date());
  return isValid(d) ? d : null;
};

/**
 * Date entry field: a regular text input (typing in the user's preferred
 * format works exactly as before, with auto-formatting) plus a calendar
 * button that opens a month/day (or year/month, in partial mode) calendar
 * popover. Picking a day writes the same display-format string the text
 * input produces, so downstream parsing/validation is unchanged.
 */
export default function DateField({
  label,
  value,
  onChange,
  partial = false,
  required,
  error,
  helperText,
  size,
  fullWidth,
  autoFocus,
  sx,
  minDate,
  maxDate,
}: DateFieldProps) {
  const { t } = useTranslation();
  const { formatDate, parseDateInput, parsePartialDateInput, autoFormatDateInput, getDatePlaceholder } = useDateFormat();
  const [anchorEl, setAnchorEl] = useState<HTMLElement | null>(null);

  let calendarValue: Date | null = null;
  if (partial) {
    const stored = parsePartialDateInput(value);
    if (stored) {
      calendarValue = toDate(stored.length === 4 ? `${stored}-01-01` : stored.length === 7 ? `${stored}-01` : stored);
    }
  } else {
    calendarValue = toDate(parseDateInput(value) || '');
  }

  const handleTextChange = (raw: string) => {
    onChange(partial ? raw : autoFormatDateInput(raw, value));
  };

  const handlePick = (date: Date | null) => {
    if (date && isValid(date)) {
      onChange(formatDate(partial ? format(date, 'yyyy-MM') : format(date, 'yyyy-MM-dd')));
    }
    setAnchorEl(null);
  };

  return (
    <>
      <TextField
        label={label}
        value={value}
        onChange={(e) => handleTextChange(e.target.value)}
        placeholder={partial ? undefined : getDatePlaceholder()}
        required={required}
        error={error}
        helperText={helperText}
        size={size}
        fullWidth={fullWidth}
        autoFocus={autoFocus}
        sx={sx}
        slotProps={{
          input: {
            endAdornment: (
              <InputAdornment position="end">
                {value && (
                  <IconButton
                    size="small"
                    aria-label={t('dateField.clearDate')}
                    onClick={() => onChange('')}
                    edge="end"
                  >
                    <CloseIcon fontSize="small" />
                  </IconButton>
                )}
                <IconButton
                  size="small"
                  aria-label={t('dateField.chooseDate')}
                  onClick={(e) => setAnchorEl(e.currentTarget)}
                  edge="end"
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
        anchorOrigin={{ vertical: 'bottom', horizontal: 'left' }}
        transformOrigin={{ vertical: 'top', horizontal: 'left' }}
      >
        <LocalizationProvider dateAdapter={AdapterDateFns}>
          <DateCalendar
            value={calendarValue}
            minDate={minDate ? (toDate(minDate) ?? undefined) : undefined}
            maxDate={maxDate ? (toDate(maxDate) ?? undefined) : undefined}
            onChange={handlePick}
          />
        </LocalizationProvider>
      </Popover>
    </>
  );
}
