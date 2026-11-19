import {useCallback} from 'react';
import {GlobeAltIcon, LinkIcon, LockClosedIcon, CpuChipIcon} from '@heroicons/react/24/outline';
import {Icon} from '@astryxdesign/core/Icon';
import {Token} from '@astryxdesign/core/Token';
import {useToast} from '@astryxdesign/core/Toast';
import {t} from '../lib/i18n';
import type {Visibility} from '../lib/types';

export const VISIBILITY: Record<Visibility, {icon: typeof GlobeAltIcon; color: 'green' | 'blue' | 'gray'}> = {
  public: {icon: GlobeAltIcon, color: 'green'},
  unlisted: {icon: LinkIcon, color: 'blue'},
  private: {icon: LockClosedIcon, color: 'gray'},
};

export function VisibilityIcon({value}: {value: Visibility}) {
  return <Icon icon={VISIBILITY[value].icon} size="sm" color="secondary" label={t[value]} />;
}

const AGENTS: Record<string, string> = {'claude-code': 'Claude Code', codex: 'Codex', cursor: 'Cursor', 'gemini-cli': 'Gemini CLI'};
export function AgentToken({agent}: {agent?: string}) {
  if (!agent || agent === 'any') return null;
  return <Token size="sm" icon={<Icon icon={CpuChipIcon} size="xsm" />} label={AGENTS[agent] ?? agent} description={t.agent} />;
}

/** Copy text and confirm with a short toast. */
export function useCopy() {
  const toast = useToast();
  return useCallback(
    async (text: string) => {
      try {
        await navigator.clipboard.writeText(text);
        toast({body: t.copied, uniqueID: 'copied', autoHideDuration: 2000});
      } catch {
        toast({body: t.failed, type: 'error'});
      }
    },
    [toast],
  );
}
