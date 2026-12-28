import type { GuideBlock } from '@/generated/types';

export const GUIDE_BLOCK_TYPES = [
  'heading',
  'paragraph',
  'callout',
  'steps',
  'button',
  'video',
  'image',
] as const;
export type GuideBlockType = (typeof GUIDE_BLOCK_TYPES)[number];
export const GUIDE_TONES = ['info', 'warning', 'success'] as const;

// The same limits internal/subguide enforces; the server stays the judge.
const LIMITS = { heading: 120, text: 2000, label: 80, caption: 200, url: 2048 };
const MEDIA_NAME = /^[0-9a-f]{32}\.(mp4|webm|png|jpg|webp)$/;
const isControl = (text: string) =>
  [...text].some((ch) => {
    const code = ch.codePointAt(0) ?? 0;
    return code !== 10 && (code < 32 || (code >= 127 && code < 160));
  });

export interface GuideBlockIssue {
  field: 'text' | 'tone' | 'items' | 'label' | 'url' | 'media';
  key: string;
}

const issue = (field: GuideBlockIssue['field'], name: string): GuideBlockIssue => ({
  field,
  key: `pages.settings.guide.errors.${name}`,
});

function textIssue(
  field: GuideBlockIssue['field'],
  value: string | undefined,
  max: number,
  opts: { required?: boolean; multiline?: boolean } = {},
): GuideBlockIssue | null {
  const text = value ?? '';
  if (opts.required !== false && text.trim() === '') return issue(field, 'required');
  if ([...text].length > max) return issue(field, 'tooLong');
  if (!opts.multiline && text.includes('\n')) return issue(field, 'oneLine');
  if (isControl(text)) return issue(field, 'control');
  return null;
}

export function isGuideUrl(value: string | undefined): boolean {
  if (!value || value.length > LIMITS.url || /\s/.test(value)) return false;
  try {
    const url = new URL(value);
    return (
      (url.protocol === 'https:' || url.protocol === 'http:') && !!url.hostname && !url.username
    );
  } catch {
    return false;
  }
}

function blockIssue(block: GuideBlock): GuideBlockIssue | null {
  switch (block.type) {
    case 'heading':
      return textIssue('text', block.text, LIMITS.heading);
    case 'paragraph':
      return textIssue('text', block.text, LIMITS.text, { multiline: true });
    case 'callout':
      if (!GUIDE_TONES.includes(block.tone as (typeof GUIDE_TONES)[number]))
        return issue('tone', 'required');
      return textIssue('text', block.text, LIMITS.text, { multiline: true });
    case 'steps': {
      const items = block.items ?? [];
      if (items.length === 0) return issue('items', 'required');
      for (const item of items) {
        const found = textIssue('items', item, LIMITS.text, { multiline: true });
        if (found) return found;
      }
      return null;
    }
    case 'button':
      return (
        textIssue('label', block.label, LIMITS.label) ??
        (isGuideUrl(block.url) ? null : issue('url', 'url'))
      );
    case 'video':
    case 'image': {
      if (!block.media === !block.url) return issue('media', 'media');
      if (block.media && !MEDIA_NAME.test(block.media)) return issue('media', 'media');
      if (block.url && !isGuideUrl(block.url)) return issue('url', 'url');
      return textIssue('text', block.text, LIMITS.caption, { required: false });
    }
    default:
      return null;
  }
}

/** The first problem of each block, by its index. */
export function guideBlockIssues(blocks: GuideBlock[]): Record<number, GuideBlockIssue> {
  const out: Record<number, GuideBlockIssue> = {};
  blocks.forEach((block, i) => {
    const found = blockIssue(block);
    if (found) out[i] = found;
  });
  return out;
}

export function newGuideBlock(type: GuideBlockType): GuideBlock {
  switch (type) {
    case 'steps':
      return { type, items: [''] };
    case 'callout':
      return { type, tone: 'info', text: '' };
    case 'button':
      return { type, label: '', url: '' };
    case 'video':
    case 'image':
      return { type };
    default:
      return { type, text: '' };
  }
}

export function moveItem<T>(list: T[], from: number, to: number): T[] {
  if (to < 0 || to >= list.length || from === to) return list;
  const next = [...list];
  const [item] = next.splice(from, 1);
  next.splice(to, 0, item);
  return next;
}
