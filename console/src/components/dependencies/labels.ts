import type { ReferenceNode } from '../../client/types.gen';
import { useI18n } from '../../lib/i18n';
import { Box, Boxes, FileCog, FileBox, Layers3, Paperclip, Tag } from 'lucide-react';

export const icons = { tag: Tag, index: Boxes, manifest: Box, attachment: Paperclip, layer: Layers3, config: FileCog, blob: FileBox };
const labels = {
  tag: 'dag.tag', index: 'dag.index', manifest: 'dag.manifest', attachment: 'dag.attachment',
  layer: 'dag.layer', config: 'dag.config', blob: 'dag.blob',
} as const;

export function useNodeLabels() {
  const { t } = useI18n();
  const kind = (node: ReferenceNode) => t(labels[node.kind]);
  const short = (node: ReferenceNode) => node.digest.replace(/^sha256:/, '').slice(0, 12);
  const title = (node: ReferenceNode) => node.label || kind(node);
  return { kind, title, short };
}
