// material-ui
import { LoadingButton } from '@mui/lab';
import { Button, Stack, Typography } from '@mui/material';
import Dialog from '@mui/material/Dialog';
import DialogActions from '@mui/material/DialogActions';
import DialogContent from '@mui/material/DialogContent';
import DialogContentText from '@mui/material/DialogContentText';
import DialogTitle from '@mui/material/DialogTitle';
import * as React from 'react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { toHjson, toJson } from '../utils/hjson';
import { HjsonCopyButton, HjsonFormatHint, HjsonFormatToggle, useJsonDisplayPreference } from './hjsonFormatControls';

const preStyle = {
  backgroundColor: '#000',
  color: '#fff',
  padding: '10px',
  borderRadius: '5px',
  overflow: 'auto',
  maxHeight: '520px',
  maxWidth: '100%',
  width: '100%',
  margin: '0',
  position: 'relative',
  fontSize: '12px',
  fontFamily: 'monospace',
  whiteSpace: 'pre-wrap',
  wordWrap: 'break-word',
  wordBreak: 'break-all',
  lineHeight: '1.5',
  boxShadow: '0 0 10px rgba(0,0,0,0.5)',
  border: '1px solid rgba(255,255,255,0.1)',
  boxSizing: 'border-box',
  marginBottom: '10px',
  marginTop: '10px',
  marginLeft: '0',
  marginRight: '0',
  display: 'block',
  textAlign: 'left',
  verticalAlign: 'baseline',
  opacity: '1',
}

const ApiModal = ({ callback, label, processContent }) => {
    const { t } = useTranslation();
    const [openModal, setOpenModal] = useState(false);
    const [content, setContent] = useState("");
    const [loading, setLoading] = useState(true);
    const [jsonDisplay, setJsonDisplay] = useJsonDisplayPreference();

    // Show API payloads as Hjson when they are JSON: much easier to read
    // (no quotes / escaping noise), and semantically identical to the raw
    // JSON the API returned. The JSON mode renders the payload as strict,
    // fully compliant JSON for copy/paste into external JSON parsers.
    const prettyContent = (raw) => {
      if (processContent) {
        return processContent(raw);
      }
      if (typeof raw !== 'string' || raw.trim() === '') {
        return raw;
      }
      try {
        const parsed = JSON.parse(raw);
        return jsonDisplay ? toJson(parsed) : toHjson(parsed);
      } catch (e) {
        // Not JSON (e.g. plain logs / text) — leave as-is.
        return raw;
      }
    };

    // Only JSON payloads can be re-rendered.
    const previewIsJson = (() => {
      if (processContent || typeof content !== 'string' || content.trim() === '') return false;
      try { JSON.parse(content); return true; } catch (e) { return false; }
    })();
    const isTextPreview = !previewIsJson && !processContent;

    const getContent = async () => {
      setLoading(true);
      let content = await callback();
      setContent(content.data);
      setLoading(false);
    };

    useEffect(() => {
      if (openModal)
        getContent();
    }, [openModal]);

    return <>
      <Dialog open={openModal} onClose={() => setOpenModal(false)} fullWidth maxWidth={'sm'}>
          <DialogTitle>{t('global.refreshPage')}</DialogTitle>
          <DialogContent>
              <DialogContentText>
                <Stack direction="row" spacing={0.5} alignItems="center" sx={{ mb: 0.5, flexWrap: 'wrap' }}>
                  {previewIsJson && <span style={{ marginRight: 'auto' }}>{t('components.hjsonFormat.payloadFormatLabel')}</span>}
                  {previewIsJson && <HjsonFormatToggle value={jsonDisplay} onChange={setJsonDisplay} />}
                  {!isTextPreview && <HjsonCopyButton getText={() => prettyContent(content)} />}
                </Stack>
                {previewIsJson && <HjsonFormatHint json={jsonDisplay} sx={{ mb: 0.5 }} />}
                {isTextPreview && <Typography variant="caption" color="text.secondary" sx={{ display: 'block', mb: 0.5 }}>
                  {t('components.hjsonFormat.notJson')}
                </Typography>}
                <pre style={preStyle}>
                  {prettyContent(content)}
                </pre>
              </DialogContentText>
          </DialogContent>
          <DialogActions>
              <LoadingButton
                  loading={loading}
              onClick={() => {   
                  getContent()
              }}>{t('global.refresh')}</LoadingButton>
              <Button onClick={() => {
                  setOpenModal(false);           
              }}>Close</Button>
          </DialogActions>
      </Dialog>

      <Button
          disableElevation
          variant="outlined"
          color="primary"
          onClick={() => {
              setOpenModal(true);
          }}
      >
        {label}
      </Button>
    </>
};

export default ApiModal;
