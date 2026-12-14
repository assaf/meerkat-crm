import { useState } from 'react';
import {
  DialogTitle,
  DialogContent,
  DialogActions,
  TextField,
  Button,
  Box,
} from '@mui/material';
import AppDialog from './AppDialog';
import { useTranslation } from 'react-i18next';
import { useDateFormat } from '../DateFormatProvider';
import DateField from './DateField';
import { todayISO } from '../utils/today';
import ImageAttachmentField from './ImageAttachmentField';

interface AddNoteDialogProps {
  open: boolean;
  onClose: () => void;
  onSave: (content: string, date: string, image?: File) => Promise<void>;
}

export default function AddNoteDialog({ open, onClose, onSave }: AddNoteDialogProps) {
  const { t } = useTranslation();
  const { formatDate, parseDateInput } = useDateFormat();
  const [content, setContent] = useState('');
  const [date, setDate] = useState(formatDate(todayISO()));
  const [image, setImage] = useState<File | null>();
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);

  const handleSave = async () => {
    if (!content.trim()) {
      setError(t('noteDialog.required'));
      return;
    }

    const parsedDate = parseDateInput(date);
    if (date && !parsedDate) {
      setError(t('noteDialog.dateError'));
      return;
    }

    setSaving(true);
    try {
      await onSave(content, parsedDate || todayISO(), image ?? undefined);
      handleClose();
    } catch {
      setError(t('noteDialog.saveError'));
    } finally {
      setSaving(false);
    }
  };

  const handleClose = () => {
    setContent('');
    setDate(formatDate(todayISO()));
    setImage(undefined);
    setError('');
    onClose();
  };

  return (
    <AppDialog open={open} onClose={handleClose} maxWidth="sm" fullWidth>
      <DialogTitle>{t('noteDialog.title')}</DialogTitle>
      <DialogContent>
        <Box sx={{ pt: 1, display: 'flex', flexDirection: 'column', gap: 2 }}>
          <TextField
            label={t('noteDialog.content')}
            placeholder={t('noteDialog.contentPlaceholder')}
            multiline
            rows={4}
            value={content}
            onChange={(e) => {
              setContent(e.target.value);
              setError('');
            }}
            error={!!error}
            helperText={error}
            fullWidth
            required
            autoFocus
          />
          <DateField label={t('noteDialog.date')} value={date} onChange={setDate} fullWidth />
          <ImageAttachmentField type="notes" value={image} onChange={setImage} />
        </Box>
      </DialogContent>
      <DialogActions>
        <Button onClick={handleClose} disabled={saving}>
          {t('noteDialog.cancel')}
        </Button>
        <Button onClick={handleSave} variant="contained" disabled={saving}>
          {t('noteDialog.save')}
        </Button>
      </DialogActions>
    </AppDialog>
  );
}
