import {useState} from 'react';
import {PlusIcon, KeyIcon, NoSymbolIcon, ArrowDownTrayIcon, ExclamationTriangleIcon} from '@heroicons/react/24/outline';
import {Layout, LayoutContent} from '@astryxdesign/core/Layout';
import {VStack, HStack, StackItem} from '@astryxdesign/core/Stack';
import {Heading, Text} from '@astryxdesign/core/Text';
import {IconButton} from '@astryxdesign/core/IconButton';
import {Icon} from '@astryxdesign/core/Icon';
import {Button} from '@astryxdesign/core/Button';
import {Card} from '@astryxdesign/core/Card';
import {List, ListItem} from '@astryxdesign/core/List';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {Skeleton} from '@astryxdesign/core/Skeleton';
import {Dialog, DialogHeader} from '@astryxdesign/core/Dialog';
import {AlertDialog} from '@astryxdesign/core/AlertDialog';
import {TextInput} from '@astryxdesign/core/TextInput';
import {CodeBlock} from '@astryxdesign/core/CodeBlock';
import {Banner} from '@astryxdesign/core/Banner';
import {Token} from '@astryxdesign/core/Token';
import {useToast} from '@astryxdesign/core/Toast';
import {api, download, send} from '../lib/api';
import {useResource} from '../lib/data';
import {relative, t} from '../lib/i18n';
import type {Connection} from '../lib/types';

export function Agents() {
  const toast = useToast();
  const {data, error, reload, setData} = useResource<Connection[]>('/connections');
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState('');
  const [created, setCreated] = useState<Connection | null>(null);
  const [revoking, setRevoking] = useState<Connection | null>(null);
  const [busy, setBusy] = useState(false);
  const active = (data ?? []).filter(item => !item.revoked).sort((a, b) => b.created_at.localeCompare(a.created_at));
  const close = () => {
    setCreating(false);
    setCreated(null);
    setName('');
  };
  const create = async () => {
    if (busy) return;
    setBusy(true);
    try {
      const record = await send<Connection>('/connections', {name: name.trim()});
      setCreated(record);
      setData(current => [{...record, token: undefined}, ...(current ?? [])]);
    } catch {
      toast({body: t.failed, type: 'error'});
    } finally {
      setBusy(false);
    }
  };
  const env = created ? `export AXPACE_URL=${window.location.origin}\nexport AXPACE_TOKEN=${created.token}` : '';

  return (
    <Layout
      contentWidth={900}
      content={
        <LayoutContent padding={6}>
          <VStack gap={6}>
            <HStack gap={3} vAlign="center">
              <StackItem size="fill">
                <Heading level={1}>{t.agents}</Heading>
              </StackItem>
              <IconButton
                label={t.skill}
                tooltip={t.skill}
                icon={<Icon icon={ArrowDownTrayIcon} />}
                size="lg"
                clickAction={() => download('/skills/axpace-harness.zip', 'axpace-harness.zip').catch(() => void toast({body: t.failed, type: 'error'}))}
              />
              <IconButton label={t.newToken} tooltip={t.newToken} icon={<Icon icon={PlusIcon} />} variant="primary" size="lg" onClick={() => setCreating(true)} />
            </HStack>
            {error ? (
              <EmptyState title={t.failed} icon={<Icon icon={ExclamationTriangleIcon} size="lg" />} actions={<Button label={t.retry} onClick={reload} />} />
            ) : !data ? (
              <VStack gap={2}>
                {[0, 1].map(index => (
                  <Skeleton key={index} height={56} index={index} />
                ))}
              </VStack>
            ) : active.length === 0 ? (
              <EmptyState title={t.empty} icon={<Icon icon={KeyIcon} size="lg" />} actions={<Button label={t.newToken} variant="primary" icon={<Icon icon={PlusIcon} />} onClick={() => setCreating(true)} />} />
            ) : (
              <Card padding={1}>
                <List hasDividers>
                  {active.map(item => (
                    <ListItem
                      key={item.id}
                      label={item.name}
                      startContent={<Icon icon={KeyIcon} color="secondary" />}
                      description={item.last_seen_at ? `${t.lastSeen} · ${relative(item.last_seen_at)}` : t.never}
                      endContent={<IconButton label={t.revoke} tooltip={t.revoke} icon={<Icon icon={NoSymbolIcon} />} variant="ghost" onClick={() => setRevoking(item)} />}
                    />
                  ))}
                </List>
              </Card>
            )}
          </VStack>

          <Dialog isOpen={creating} onOpenChange={open => !open && close()} width={480} purpose="form">
            <DialogHeader title={t.newToken} onOpenChange={open => !open && close()} />
            <VStack gap={4} padding={6}>
              {created ? (
                <>
                  <Banner status="warning" title={t.tokenOnce} />
                  <CodeBlock code={env} language="bash" width="100%" isWrapped />
                  <HStack hAlign="end">
                    <Token label={created.name} icon={<Icon icon={KeyIcon} size="xsm" />} />
                  </HStack>
                </>
              ) : (
                <form
                  onSubmit={event => {
                    event.preventDefault();
                    if (name.trim()) void create();
                  }}>
                  <VStack gap={4}>
                    <TextInput label={t.tokenName} value={name} onChange={setName} placeholder="Claude Code · MacBook" size="lg" hasAutoFocus />
                    <Button label={t.create} variant="primary" size="lg" width="100%" type="submit" isLoading={busy} isDisabled={!name.trim()} />
                  </VStack>
                </form>
              )}
            </VStack>
          </Dialog>

          <AlertDialog
            isOpen={revoking !== null}
            onOpenChange={open => !open && setRevoking(null)}
            title={t.revokeTitle}
            description={t.revokeBody}
            actionLabel={t.revoke}
            cancelLabel={t.cancel}
            isActionLoading={busy}
            onAction={async () => {
              if (!revoking) return;
              setBusy(true);
              try {
                await api(`/connections/${revoking.id}`, {method: 'DELETE'});
                setData(current => (current ?? []).map(item => (item.id === revoking.id ? {...item, revoked: true} : item)));
              } catch {
                toast({body: t.failed, type: 'error'});
              } finally {
                setBusy(false);
                setRevoking(null);
              }
            }}
          />
        </LayoutContent>
      }
    />
  );
}
