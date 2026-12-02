import { act, render } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

// Persian and Arabic got translated strings in a left-to-right page: neither the document
// nor Ant Design was told the language runs right to left.
describe('panel direction follows the language', () => {
  afterEach(() => {
    document.cookie = 'lang=; expires=Thu, 01 Jan 1970 00:00:00 GMT; path=/';
    document.documentElement.removeAttribute('dir');
  });

  async function boot(locale: string) {
    vi.resetModules();
    document.cookie = `lang=${locale}; path=/`;
    const { readyI18n } = await import('@/i18n/react');
    const { AntdRootConfig } = await import('@/i18n/AntdRootConfig');
    const { Empty } = await import('antd');
    const i18n = await readyI18n('panel');
    const view = render(
      <AntdRootConfig>
        <Empty />
      </AntdRootConfig>,
    );
    return { i18n, view };
  }

  it.each([
    ['fa-IR', 'rtl'],
    ['ar-EG', 'rtl'],
    ['en-US', 'ltr'],
    ['ru-RU', 'ltr'],
  ])('lays out the %s panel %s, page and components alike', async (locale, dir) => {
    const { view } = await boot(locale);
    expect(document.documentElement.dir).toBe(dir);
    expect(document.documentElement.lang).toBe(locale);
    expect(view.container.querySelector('.ant-empty')?.classList.contains('ant-empty-rtl')).toBe(
      dir === 'rtl',
    );
  });

  it('switches direction live when the language changes', async () => {
    const { i18n, view } = await boot('en-US');
    await act(async () => {
      await i18n.changeLanguage('fa-IR');
    });
    expect(document.documentElement.dir).toBe('rtl');
    expect(document.documentElement.lang).toBe('fa-IR');
    expect(view.container.querySelector('.ant-empty-rtl')).not.toBeNull();

    await act(async () => {
      await i18n.changeLanguage('en-US');
    });
    expect(document.documentElement.dir).toBe('ltr');
    expect(view.container.querySelector('.ant-empty-rtl')).toBeNull();
  });
});
