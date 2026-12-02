import { Outlet } from 'react-router';
import { useTranslation } from 'react-i18next';

import { useWebSocketBridge } from '@/api/websocketBridge';
import { usePageTitle } from '@/hooks/usePageTitle';
import CommandPalette from '@/components/command-palette/CommandPalette';

// Every page puts its content in the layout's <main>; keyboard users skip the sidebar to it.
function skipToContent() {
  const main = document.querySelector<HTMLElement>('main');
  if (!main) return;
  if (!main.hasAttribute('tabindex')) main.setAttribute('tabindex', '-1');
  main.focus();
}

export default function PanelLayout() {
  const { t } = useTranslation();
  useWebSocketBridge();
  usePageTitle();
  return (
    <>
      <button type="button" className="mf-skip-link" onClick={skipToContent}>
        {t('menu.skipToContent')}
      </button>
      <Outlet />
      <CommandPalette />
    </>
  );
}
