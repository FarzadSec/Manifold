import { createContext, useContext } from 'react';

import type { MiniApp } from './telegram';

export interface SubActions {
  copy: (value: string, toast?: string) => void;
  /** Saves a file the subscription server serves; inside Telegram, Telegram does it. */
  download: (url: string, fileName: string) => void;
  /** Opens an http(s) link outside the page, in the phone's browser when inside Telegram. */
  openLink: (url: string) => void;
  miniApp: MiniApp | null;
}

export function browserActions(copy: SubActions['copy'], miniApp: MiniApp | null): SubActions {
  return {
    copy,
    miniApp,
    download: (url, fileName) => {
      if (miniApp) {
        miniApp.download(url, fileName);
        return;
      }
      const link = document.createElement('a');
      link.href = url;
      link.download = fileName;
      link.rel = 'noopener';
      document.body.appendChild(link);
      link.click();
      link.remove();
    },
    openLink: (url) => {
      if (miniApp && /^https?:/i.test(url)) {
        miniApp.openLink(url);
        return;
      }
      window.open(url, '_blank', 'noopener,noreferrer');
    },
  };
}

export const SubActionsContext = createContext<SubActions>(browserActions(() => {}, null));

export function useSubActions(): SubActions {
  return useContext(SubActionsContext);
}
