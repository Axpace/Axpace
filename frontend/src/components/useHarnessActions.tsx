import {useState} from 'react';
import {AlertDialog} from '@astryxdesign/core/AlertDialog';
import {useToast} from '@astryxdesign/core/Toast';
import {ApiError} from '../lib/api';
import {removeHarness, setVisibility} from '../lib/harness';
import {t} from '../lib/i18n';
import type {Environment, Visibility} from '../lib/types';

/** Optimistic visibility change and a confirmed delete, shared by the list and the detail page. */
export function useHarnessActions(onChanged: (item: Environment) => void, onDeleted: (id: string) => void) {
  const toast = useToast();
  const [pending, setPending] = useState<Environment | null>(null);
  const [busy, setBusy] = useState(false);
  const changeVisibility = async (item: Environment, visibility: Visibility) => {
    onChanged({...item, visibility});
    try {
      await setVisibility(item, visibility);
      toast({body: t.saved, uniqueID: 'saved', autoHideDuration: 2000});
    } catch {
      onChanged(item);
      toast({body: t.failed, type: 'error'});
    }
  };
  const dialog = (
    <AlertDialog
      isOpen={pending !== null}
      onOpenChange={open => !open && setPending(null)}
      title={t.deleteTitle}
      description={t.deleteBody}
      actionLabel={t.delete}
      cancelLabel={t.cancel}
      isActionLoading={busy}
      onAction={async () => {
        if (!pending) return;
        setBusy(true);
        try {
          await removeHarness(pending.id);
          onDeleted(pending.id);
          toast({body: t.deleted});
        } catch (reason) {
          toast({body: reason instanceof ApiError && reason.status === 409 ? t.inUse : t.failed, type: 'error'});
        } finally {
          setBusy(false);
          setPending(null);
        }
      }}
    />
  );
  return {changeVisibility, askDelete: setPending, dialog};
}
