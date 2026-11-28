import { useMutation, useQueryClient } from '@tanstack/react-query';
import { updateRepository } from '../../client/sdk.gen';
import type { RepositoryFormatConfig, UpstreamConfigInputWritable } from '../../client/types.gen';
import { useToast } from '../../components/ui/Toast';
import { unwrap } from '../../lib/api';
import { useI18n } from '../../lib/i18n';
import type { WritePolicy } from '../../lib/m1Payloads';

export function useRepositorySettingsMutation(id: string) {
  const { t } = useI18n();
  const toast = useToast();
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (patch: {
      anonymousRead?: boolean;
      online?: boolean;
      writePolicy?: WritePolicy;
      quotaBytes?: number;
      quotaWarnPercent?: number;
      memberIds?: string[];
      upstream?: UpstreamConfigInputWritable;
      formatConfig?: RepositoryFormatConfig;
    }) => unwrap(await updateRepository({ path: { id }, body: patch })),
    onSuccess: () => {
      toast.success(t('toast.saved'));
      void qc.invalidateQueries({ queryKey: ['repository', id] });
      void qc.invalidateQueries({ queryKey: ['repositories'] });
    },
    onError: (err) => toast.apiError(err),
  });
}
