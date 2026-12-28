import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';

import { keys } from '@/api/queryKeys';
import { GuideViewSchema } from '@/generated/zod';
import type { GuideBlock, GuideView, SubGuideMedia } from '@/generated/types';
import { HttpUtil } from '@/utils';
import { parseMsg } from '@/utils/zodValidate';

const JSON_HEADERS = { headers: { 'Content-Type': 'application/json' } } as const;
const EMPTY: GuideView = { sections: [], media: [], maxUploadMB: 0 };

export interface GuideKey {
  tab: string;
  platform: string;
  lang: string;
}

async function fetchGuide(): Promise<GuideView> {
  const msg = await HttpUtil.get('/panel/api/subGuide', undefined, { silent: true });
  if (!msg?.success) throw new Error(msg?.msg || 'Failed to load the connection guide');
  return (parseMsg(msg, GuideViewSchema, 'sub-guide').obj as GuideView | null) ?? EMPTY;
}

export function useSubGuide() {
  const queryClient = useQueryClient();
  const query = useQuery({ queryKey: keys.subGuide.view(), queryFn: fetchGuide });
  const refresh = () => queryClient.invalidateQueries({ queryKey: keys.subGuide.view() });
  const onDone = (msg: { success?: boolean } | undefined) => {
    if (msg?.success) refresh();
  };
  const save = useMutation({
    mutationFn: (req: GuideKey & { blocks: GuideBlock[] }) =>
      HttpUtil.post('/panel/api/subGuide/save', req, JSON_HEADERS),
    onSuccess: onDone,
  });
  const reset = useMutation({
    mutationFn: (req: GuideKey) => HttpUtil.post('/panel/api/subGuide/reset', req, JSON_HEADERS),
    onSuccess: onDone,
  });
  const upload = useMutation({
    mutationFn: (file: File) => {
      const form = new FormData();
      form.append('file', file);
      return HttpUtil.post<SubGuideMedia>('/panel/api/subGuide/media/upload', form, {
        headers: { 'Content-Type': 'multipart/form-data' },
      });
    },
    onSuccess: onDone,
  });
  const removeMedia = useMutation({
    mutationFn: (name: string) => HttpUtil.post(`/panel/api/subGuide/media/del/${name}`),
    onSuccess: onDone,
  });
  return {
    view: query.data ?? EMPTY,
    loading: query.isFetching,
    fetchError: query.error ? (query.error as Error).message : '',
    saving: save.isPending || reset.isPending,
    uploading: upload.isPending,
    save: (req: GuideKey & { blocks: GuideBlock[] }) => save.mutateAsync(req),
    reset: (req: GuideKey) => reset.mutateAsync(req),
    upload: (file: File) => upload.mutateAsync(file),
    removeMedia: (name: string) => removeMedia.mutateAsync(name),
  };
}
