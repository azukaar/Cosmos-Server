// material-ui
import { Alert, FormControlLabel, IconButton, Snackbar, Stack, Switch, Tooltip, Typography, useTheme } from '@mui/material';
import { CopyOutlined, DownloadOutlined } from '@ant-design/icons';
import * as React from 'react';
import { useState } from 'react';
import { Trans, useTranslation } from 'react-i18next';

// The view controls shared by every compose/JSON payload screen.
//
// Hjson is a superset of JSON, so parsing is always relaxed and only the display
// side needs a switch. The choice is remembered per browser.
import hjsonMark from '../assets/images/icons/hjson-mark.svg';

export const HjsonDocsUrl = 'https://hjson.github.io/';

const STORAGE_KEY = 'cosmos-hjson-json-display';

// The size of the two switch icons. 16px is what the copy and download icons in
// the same row compute to: the theme's IconButton override gives sizeMedium
// `fontSize: 1rem`.
export const ICON_PX = 16;

export const getJsonDisplayDefault = () => {
  try {
    return localStorage.getItem(STORAGE_KEY) === 'true';
  } catch (e) {
    return false;
  }
};

export const setJsonDisplayDefault = (json) => {
  try {
    localStorage.setItem(STORAGE_KEY, json ? 'true' : 'false');
  } catch (e) {
    // storage can be unavailable (private mode): the preference is per page then.
  }
};

export const useJsonDisplayPreference = () => {
  const [json, setJson] = useState(getJsonDisplayDefault);
  const update = (next) => {
    setJson(next);
    setJsonDisplayDefault(next);
  };
  return [json, update];
};

// The syntax Hjson relaxes. These are values of the translation, not text inside
// it, so translators never touch punctuation and the tooltip always shows what
// the parser really accepts.
export const HJSON_PUNCTUATION = '{}[],:';
export const HJSON_COMMENT_SYNTAX = '#, // or /* ... */';
// No angle brackets in any of these: they are interpolated into the
// translation string BEFORE Trans parses it, so a `<word>` here becomes a
// component tag with no mapping and renders as [object Object].
export const HJSON_MULTILINE_SYNTAX = "''' a value across lines '''";

// A snippet of syntax inside a tooltip: in a proportional font `{` `[` `,` run
// together, so these render monospace on their own chip.
const CodeChip = ({ children }) => (
  <Typography component="span" sx={{
    fontFamily: 'IBM Plex Mono, monospace',
    fontSize: '0.85em',
    px: 0.5,
    mx: 0.25,
    borderRadius: '4px',
    bgcolor: 'rgba(255,255,255,0.18)',
    whiteSpace: 'pre',
  }}>
    {children}
  </Typography>
);

// The official Hjson mark: icon-icons 130461 `file_type_light_hjson` (Seti
// theme) — https://icon-icons.com/icon/file-type-light-hjson/130461 . The
// full-colour asset is vendored at assets/images/icons/hjson.svg (the icon-icons
// CDN answers 403 to non-browser clients, so it cannot be fetched), and
// assets/images/icons/hjson-mark.svg is the same path data with the viewBox set
// to the artwork's bounding box.
//
// The switch paints it as a monochrome mask in currentColor, the way the
// @ant-design icons next to it paint, so it matches them in colour and size: the
// 32x32 canvas of the original carries ~7 units of padding on every side, which
// at 16px would still read as a gap, so the cropped variant fills the box.
// 16px is what the copy/download icons in the same row compute to (the theme's
// IconButton override sets sizeMedium to fontSize 1rem), `contain` keeps the
// mark's aspect ratio (the row centres it, being a flex child).
export const HjsonIcon = ({ style, size = ICON_PX }) => (
  <span
    role="presentation"
    aria-hidden="true"
    style={{
      width: size,
      height: size,
      display: 'block',
      flex: '0 0 auto',
      backgroundColor: 'currentColor',
      WebkitMaskImage: `url(${hjsonMark})`,
      maskImage: `url(${hjsonMark})`,
      WebkitMaskRepeat: 'no-repeat',
      maskRepeat: 'no-repeat',
      WebkitMaskSize: 'contain',
      maskSize: 'contain',
      WebkitMaskPosition: 'center',
      maskPosition: 'center',
      ...style,
    }}
  />
);

// The docs link, as an element <Trans> can map its <a> to. Taking the children
// explicitly is what gives the anchor its content (the link text lives in the
// translation) and keeps it accessible.
const DocsLink = ({ children }) => (
  <a href={HjsonDocsUrl} target="_blank" rel="noopener noreferrer" style={{ textDecoration: 'underline' }}>
    {children}
  </a>
);

// The format switch's tooltip: what Hjson is, what it allows, and the link to the
// docs. The whole text is one translation unit (Trans), with the syntax above as
// placeholders and <code>/<a> mapped to elements — the chips need styling and the
// link needs a target, so neither can stay plain text. `extra` adds a line (the
// compose import lists the formats it accepts).
export const HjsonFormatTooltip = ({ extra }) => {
  return (
    <Stack spacing={0.5}>
      <Typography component="div" variant="body2" sx={{ whiteSpace: 'pre-line' }}>
        <Trans
          i18nKey="components.hjsonFormat.hjsonSwitchTooltip"
          values={{
            punctuation: HJSON_PUNCTUATION,
            commentSyntax: HJSON_COMMENT_SYNTAX,
            multilineSyntax: HJSON_MULTILINE_SYNTAX,
          }}
          components={{
            code: <CodeChip />,
            a: <DocsLink />,
          }}
        />
      </Typography>
      {extra && <Typography component="div" variant="body2">{extra}</Typography>}
    </Stack>
  );
};

// A view switch: the icon NEXT TO the knob, then the knob. Small MUI switch, so
// it lines up with the icon buttons it sits beside.
//
// The icon stays outside the switch. In the knob it is crushed (the knob is 20px)
// and the control stops reading as a switch. Both icons paint with currentColor —
// the Hjson mark as a mask, the antd clock from its font — so the icon takes the
// accent of the state it describes: text colour while off, primary while on.
//
// A checked switch is two-tone, from both accents of the theme: primary knob on a
// secondary track. MUI's `color` prop tints knob and track with the same hue,
// which is what made the switches look like one flat colour. Unchecked, MUI's
// grey knob on grey track already reads as two parts, so that is left alone.
//
// `interactive` marks the tooltips that carry a link. MUI's tooltip is already
// interactive — its popper takes pointer events while open and hovering the popper
// runs the same hover handler as the switch, which keeps it open. What a link
// needs on top is a grace period for the gap between switch and popper: leaving
// the switch schedules a close, hovering the popper inside that window cancels it.
// With the default `leaveDelay` of 0 the tooltip is gone before the pointer
// arrives, so the link can never be clicked.
const IconSwitch = ({ checked, onChange, icon, label, tooltip, interactive }) => {
  const theme = useTheme();
  return (
    <Tooltip
      title={tooltip}
      placement="top"
      leaveDelay={interactive ? 300 : 0}
      // 300px from the tooltip override is too narrow for the syntax list, which
      // then clips its longest line
      slotProps={{ tooltip: { sx: { maxWidth: 460 } } }}
    >
      <Stack direction="row" spacing={0.75} alignItems="center" sx={{ display: 'inline-flex' }}>
        <span style={{ display: 'block', color: checked ? theme.palette.primary.main : theme.palette.text.secondary }}>
          {icon}
        </span>
        <Switch
          size="small"
          checked={checked}
          onChange={(e) => onChange(e.target.checked)}
          inputProps={{ 'aria-label': label }}
          sx={{
            // The field has to read as smaller than the knob running over it. MUI's
            // small switch is a 40x24 box with 7px padding, so its track fills a
            // 26x10 content box with borderRadius 14/2 = 7 — already a pill. The
            // dense row this used to set `p: 0.25`, which stretches that content box
            // to 36x20 while the radius stays 7: a fat rounded rectangle, TALLER
            // than the 16px knob it is supposed to sit behind. The padding is
            // therefore left as MUI ships it and only the height is pulled in (8px
            // with a radius of exactly half = a clean pill). The width is not
            // touched: the track is a flex child, so a narrower width would sit at
            // flex-start and stop being centred under the knob's travel.
            '& .MuiSwitch-track': {
              height: 8,
              // a string on purpose: a number here is multiplied by
              // theme.shape.borderRadius (4), so `4` compiled to 16px — it only
              // looked right because the browser clamps a radius larger than half
              // the box. 4px is exactly half the height, so the pill is explicit.
              borderRadius: '4px',
              alignSelf: 'center',
              backgroundColor: theme.palette.mode === 'dark' ? theme.palette.grey[600] : theme.palette.grey[400],
              opacity: 1,
            },
            '& .MuiSwitch-switchBase.Mui-checked': {
              color: theme.palette.primary.main,
              '&:hover': { backgroundColor: theme.palette.primary.main + '22' },
            },
            '& .MuiSwitch-switchBase.Mui-checked + .MuiSwitch-track': {
              backgroundColor: theme.palette.secondary.main,
              opacity: 1,
            },
          }}
        />
      </Stack>
    </Tooltip>
  );
};

// The format switch: on = the Hjson view, off = strict JSON. The Hjson mark is
// the icon; the tooltip is the aria-label and explains what Hjson is.
export const HjsonFormatToggle = ({ value, onChange, tooltip, ariaLabel }) => {
  const { t } = useTranslation();
  return (
    <IconSwitch
      checked={!value}
      onChange={(next) => onChange(!next)}
      icon={<HjsonIcon />}
      label={ariaLabel || t('components.hjsonFormat.hjsonSwitchAria')}
      tooltip={tooltip || <HjsonFormatTooltip />}
      interactive
    />
  );
};

// Keep react-simple-code-editor's undo stack in step with documents the app
// writes. The editor intercepts Ctrl+Z (Cmd+Z) and restores from a history of its
// own that records only what is typed, never a document the app replaces; without
// a re-seed, undo lands in the document the format switch replaced — the other
// format on screen, switch unchanged. The onValueChange wrapper is what tells the
// two apart (the editor reports its own undo/redo through it too), so the stack is
// re-seeded only for a write from outside the editor and typed edits stay undoable.
// Which config a screen shows: the values the user set (container config minus
// image defaults) or everything Docker resolved at runtime. Shared by the
// compose editor and the Docker setup form so both offer the identical switch.
export const HjsonSourceToggle = ({ runtime, onChange, label }) => {
  const theme = useTheme();
  const { t } = useTranslation();
  return (
    <FormControlLabel
      control={
        <Switch
          checked={runtime}
          onChange={(e) => onChange(e.target.checked)}
          size="small"
          inputProps={{ 'aria-label': label || t('mgmt.servapps.compose.sourceRuntimeSwitch') }}
          sx={{
            '& .MuiSwitch-switchBase.Mui-checked': {
              color: theme.palette.primary.main,
              '&:hover': { backgroundColor: theme.palette.primary.main + '22' },
            },
            '& .MuiSwitch-switchBase.Mui-checked + .MuiSwitch-track': {
              backgroundColor: theme.palette.primary.main,
              opacity: 1,
            },
            '& .MuiSwitch-track': {
              backgroundColor: theme.palette.mode === 'dark'
                ? theme.palette.grey[600]
                : theme.palette.grey[400],
              opacity: 1,
            },
          }}
        />
      }
      label={
        <Typography variant="body2" sx={{ color: theme.palette.text.primary }}>
          {label || t('mgmt.servapps.compose.sourceRuntimeSwitch')}
        </Typography>
      }
      sx={{ '& .MuiFormControlLabel-label': { color: theme.palette.text.primary } }}
    />
  );
};

export const useEditorSession = (text, onValueChange) => {
  const editorRef = React.useRef(null);
  const reported = React.useRef(text);
  const handleValueChange = React.useCallback(
    (code) => {
      reported.current = code;
      onValueChange(code);
    },
    [onValueChange],
  );
  React.useEffect(() => {
    if (text === reported.current) {
      return;
    }
    reported.current = text;
    const editor = editorRef.current;
    if (!editor) {
      return;
    }
    editor.session = {
      history: {
        stack: [{ value: text, selectionStart: 0, selectionEnd: 0, timestamp: 0 }],
        offset: 0,
      },
    };
  }, [text]);
  return { editorRef, handleValueChange };
};

// The caption under the editor: which format is on screen, and nothing else.
export const HjsonFormatHint = ({ json, sx }) => {
  const { t } = useTranslation();
  return (
    <Typography variant="caption" color="text.secondary" sx={{ display: 'block', ...sx }}>
      {t(json ? 'components.hjsonFormat.jsonHint' : 'components.hjsonFormat.hjsonHint')}
    </Typography>
  );
};

export const HjsonCopyButton = ({ getText, label, tooltip, style, size }) => {
  const { t } = useTranslation();
  const [copied, setCopied] = useState(false);

  const copy = async () => {
    let text;
    try {
      text = typeof getText === 'function' ? getText() : getText;
    } catch (e) {
      console.error(e);
      return;
    }
    if (text === undefined || text === null) return;
    text = String(text);
    let ok = true;
    try {
      await navigator.clipboard.writeText(text);
    } catch (e) {
      // The Clipboard API needs a secure context; execCommand covers plain HTTP.
      try {
        const ta = document.createElement('textarea');
        ta.value = text;
        ta.style.position = 'fixed';
        ta.style.opacity = '0';
        document.body.appendChild(ta);
        ta.select();
        document.execCommand('copy');
        document.body.removeChild(ta);
      } catch (e2) {
        ok = false;
        console.error(e2);
      }
    }
    if (ok) setCopied(true);
  };

  return <>
    <Tooltip title={tooltip || t('components.hjsonFormat.copyTooltip')} placement="top">
      <IconButton onClick={copy} size={size} style={style} aria-label={label || t('components.hjsonFormat.copy')}>
        <CopyOutlined />
      </IconButton>
    </Tooltip>
    <Snackbar
      open={copied}
      autoHideDuration={2500}
      onClose={() => setCopied(false)}
      anchorOrigin={{ vertical: 'bottom', horizontal: 'center' }}
    >
      <Alert severity="success" variant="filled" onClose={() => setCopied(false)}>
        {t('components.hjsonFormat.copied')}
      </Alert>
    </Snackbar>
  </>;
};

// Downloads strict JSON whatever the view shows, so the file is one any JSON
// parser takes. DownloadOutlined (arrow into tray); a bare down arrow reads as
// 'scroll/expand'.
export const HjsonExportButton = ({ getText, filename = 'compose.json', tooltip, style, size }) => {
  const { t } = useTranslation();

  const exportFile = async () => {
    let content;
    try {
      content = typeof getText === 'function' ? getText() : getText;
      if (typeof content !== 'string') content = JSON.stringify(content, null, 2);
    } catch (e) {
      console.error(e);
      return;
    }
    if (content === undefined || content === null) return;

    const blob = new Blob([String(content)], { type: 'application/json;charset=utf-8' });
    const link = document.createElement('a');
    link.href = URL.createObjectURL(blob);
    link.download = filename;
    document.body.appendChild(link);
    link.click();
    document.body.removeChild(link);
    // Firefox needs the object URL to outlive the click.
    setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  };

  return (
    <Tooltip title={tooltip || t('components.hjsonFormat.exportTooltip')} placement="top">
      <IconButton onClick={exportFile} size={size} style={style} aria-label={t('components.hjsonFormat.export')}>
        <DownloadOutlined />
      </IconButton>
    </Tooltip>
  );
};

// The one row of view actions: the format switch, copy and export.
// `formatTooltipExtra` adds a line to the format tooltip.
export const HjsonViewToolbar = ({
  json, onJsonChange,
  getText, exportText, filename,
  formatTooltipExtra,
  sx,
}) => (
  <Stack direction="row" spacing={1} alignItems="center" sx={sx}>
    <HjsonFormatToggle value={json} onChange={onJsonChange} tooltip={formatTooltipExtra ? <HjsonFormatTooltip extra={formatTooltipExtra} /> : undefined} />
    {getText && <HjsonCopyButton getText={getText} />}
    {exportText && <HjsonExportButton getText={exportText} filename={filename} />}
  </Stack>
);
