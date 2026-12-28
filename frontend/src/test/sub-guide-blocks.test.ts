import { describe, expect, it } from 'vitest';

import { guideBlockIssues, moveItem, newGuideBlock } from '@/lib/subGuide/blocks';

// The editor holds back Save on what the server refuses, so an admin sees the field at fault
// instead of a failed request.
describe('guideBlockIssues', () => {
  it('names the block and field the server would refuse', () => {
    expect(
      guideBlockIssues([
        { type: 'heading', text: 'نصب' },
        { type: 'button', label: 'دانلود', url: 'javascript://x.com/%0Aalert(1)' },
        { type: 'steps', items: ['یک', '  '] },
        { type: 'video' },
        { type: 'callout', tone: 'info', text: '' },
        { type: 'heading', text: 'a\nb' },
      ]),
    ).toEqual({
      1: { field: 'url', key: 'pages.settings.guide.errors.url' },
      2: { field: 'items', key: 'pages.settings.guide.errors.required' },
      3: { field: 'media', key: 'pages.settings.guide.errors.media' },
      4: { field: 'text', key: 'pages.settings.guide.errors.required' },
      5: { field: 'text', key: 'pages.settings.guide.errors.oneLine' },
    });
  });

  it('passes a link with a host and an upload or a link for a video', () => {
    expect(
      guideBlockIssues([
        { type: 'button', label: 'WireGuard', url: 'https://www.wireguard.com/install/' },
        { type: 'video', media: '0123456789abcdef0123456789abcdef.mp4' },
        { type: 'image', url: 'http://example.com/a.png', text: 'x' },
      ]),
    ).toEqual({});
  });

  it('counts Persian text by letters, not bytes', () => {
    expect(guideBlockIssues([{ type: 'heading', text: 'ب'.repeat(120) }])).toEqual({});
    expect(guideBlockIssues([{ type: 'heading', text: 'ب'.repeat(121) }])).toEqual({
      0: { field: 'text', key: 'pages.settings.guide.errors.tooLong' },
    });
  });
});

describe('editing helpers', () => {
  it('moves a block up and down and leaves an impossible move alone', () => {
    expect(moveItem(['a', 'b', 'c'], 2, 1)).toEqual(['a', 'c', 'b']);
    expect(moveItem(['a', 'b', 'c'], 0, -1)).toEqual(['a', 'b', 'c']);
  });

  it('starts every block type in a shape the editor can fill', () => {
    expect(newGuideBlock('steps')).toEqual({ type: 'steps', items: [''] });
    expect(newGuideBlock('callout')).toEqual({ type: 'callout', tone: 'info', text: '' });
  });
});
