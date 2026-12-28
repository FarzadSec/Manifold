import { Fragment, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button } from 'antd';
import { DownloadOutlined, PlayCircleOutlined } from '@ant-design/icons';

import type { GuideBlock } from '@/generated/types';
import { lineDirection } from './subPageModel';
import { useSubActions } from './subActions';
import './SubGuideBlocks.css';

interface SubGuideBlocksProps {
  blocks: GuideBlock[];
  dir: 'rtl' | 'ltr';
  lang: 'fa' | 'en';
  /** Where an upload is fetched from: the subscription server on the page, the panel in the editor. */
  mediaUrl: (name: string) => string;
}

const PERSIAN_DIGITS = '۰۱۲۳۴۵۶۷۸۹';

function stepNumber(n: number, lang: 'fa' | 'en'): string {
  const s = String(n);
  return lang === 'fa' ? s.replace(/\d/g, (d) => PERSIAN_DIGITS[Number(d)]) : s;
}

function withBold(text: string): ReactNode[] {
  return text
    .split(/(\*\*[^*\n]+\*\*)/g)
    .map((part, i) =>
      part.startsWith('**') && part.endsWith('**') && part.length > 4 ? (
        <strong key={i}>{part.slice(2, -2)}</strong>
      ) : (
        <Fragment key={i}>{part}</Fragment>
      ),
    );
}

// Each line is its own paragraph, so a command among Persian lines can read left to right.
function GuideText({ text, dir }: { text: string; dir: 'rtl' | 'ltr' }) {
  const lines = text.split('\n');
  return (
    <>
      {lines.map((line, i) => {
        const lineDir = lineDirection(line, dir);
        return (
          <span
            key={i}
            className={lineDir ? 'sub-guide-line is-code' : 'sub-guide-line'}
            dir={lineDir}
          >
            {withBold(line)}
          </span>
        );
      })}
    </>
  );
}

const DIRECT_VIDEO = /\.(mp4|webm)(\?.*)?$/i;

export default function SubGuideBlocks({ blocks, dir, lang, mediaUrl }: SubGuideBlocksProps) {
  const { t } = useTranslation();
  const { openLink } = useSubActions();

  return (
    <div className="sub-guide-blocks" dir={dir} lang={lang}>
      {blocks.map((block, index) => {
        const key = `${index}-${block.type}`;
        switch (block.type) {
          case 'heading':
            return (
              <h3 key={key} className="sub-guide-heading">
                {block.text}
              </h3>
            );
          case 'paragraph':
            return (
              <p key={key} className="sub-guide-paragraph">
                <GuideText text={block.text ?? ''} dir={dir} />
              </p>
            );
          case 'callout':
            return (
              <Alert
                key={key}
                className="sub-guide-callout"
                type={block.tone === 'warning' || block.tone === 'success' ? block.tone : 'info'}
                showIcon
                title={<GuideText text={block.text ?? ''} dir={dir} />}
              />
            );
          case 'steps':
            return (
              <ol key={key} className="sub-guide-steps">
                {(block.items ?? []).map((item, i) => (
                  <li key={i} className="sub-guide-step">
                    <span className="sub-guide-step-number" aria-hidden="true">
                      {stepNumber(i + 1, lang)}
                    </span>
                    <span className="sub-guide-step-text">
                      <GuideText text={item} dir={dir} />
                    </span>
                  </li>
                ))}
              </ol>
            );
          case 'button':
            return (
              <Button
                key={key}
                className="sub-guide-button"
                type="primary"
                size="large"
                block
                icon={<DownloadOutlined aria-hidden />}
                href={block.url}
                target="_blank"
                rel="noopener noreferrer"
                onClick={(e) => {
                  e.preventDefault();
                  if (block.url) openLink(block.url);
                }}
              >
                <bdi>{block.label}</bdi>
              </Button>
            );
          case 'video': {
            const src = block.media ? mediaUrl(block.media) : block.url;
            if (!src) return null;
            if (!block.media && !DIRECT_VIDEO.test(src)) {
              return (
                <Button
                  key={key}
                  className="sub-guide-button"
                  size="large"
                  block
                  icon={<PlayCircleOutlined aria-hidden />}
                  onClick={() => openLink(src)}
                >
                  {block.text || t('subscription.watchVideo')}
                </Button>
              );
            }
            return (
              <figure key={key} className="sub-guide-media">
                <video controls playsInline preload="metadata" src={src}>
                  <track kind="captions" />
                </video>
                {block.text && <figcaption>{block.text}</figcaption>}
              </figure>
            );
          }
          case 'image': {
            const src = block.media ? mediaUrl(block.media) : block.url;
            if (!src) return null;
            return (
              <figure key={key} className="sub-guide-media">
                <img src={src} alt={block.text ?? ''} loading="lazy" />
                {block.text && <figcaption>{block.text}</figcaption>}
              </figure>
            );
          }
          default:
            return null;
        }
      })}
    </div>
  );
}
