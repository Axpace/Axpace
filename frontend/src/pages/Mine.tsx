import {lazy, Suspense, useMemo, useState} from 'react';
import {PlusIcon, FolderIcon} from '@heroicons/react/24/outline';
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
import {VisibilityControl} from '../components/VisibilityControl';
import {useHarnessActions} from '../components/useHarnessActions';
import {useResource} from '../lib/data';
import {useAuth} from '../lib/auth';
import {relative, t} from '../lib/i18n';
import type {Catalog} from '../lib/types';

const AddHarness = lazy(() => import('../components/AddHarness').then(m => ({default: m.AddHarness})));

export function Mine() {
  const {user} = useAuth();
  const {data, error, reload, setData} = useResource<Catalog>('/catalog');
  const [adding, setAdding] = useState(false);
  const mine = useMemo(
    () => (data?.environments ?? []).filter(item => item.creator_id === user?.id).sort((a, b) => (b.harness?.updated_at ?? b.created_at ?? '').localeCompare(a.harness?.updated_at ?? a.created_at ?? '')),
    [data, user],
  );
  const update = (next: (items: Catalog['environments']) => Catalog['environments']) => setData(current => (current ? {...current, environments: next(current.environments)} : current));
  const {changeVisibility} = useHarnessActions(
    item => update(items => items.map(entry => (entry.id === item.id ? item : entry))),
    id => update(items => items.filter(entry => entry.id !== id)),
  );

  return (
    <Layout
      contentWidth={900}
      content={
        <LayoutContent padding={6}>
          <VStack gap={6}>
            <HStack gap={3} vAlign="center">
              <StackItem size="fill">
                <Heading level={1}>{t.mine}</Heading>
              </StackItem>
              <IconButton label={t.add} tooltip={t.add} icon={<Icon icon={PlusIcon} />} variant="primary" size="lg" onClick={() => setAdding(true)} />
            </HStack>
            {error ? (
              <EmptyState title={t.failed} icon={<Icon icon={FolderIcon} size="lg" />} actions={<Button label={t.retry} onClick={reload} />} />
            ) : !data ? (
              <VStack gap={2}>
                {[0, 1, 2].map(index => (
                  <Skeleton key={index} height={64} index={index} />
                ))}
              </VStack>
            ) : mine.length === 0 ? (
              <EmptyState title={t.empty} icon={<Icon icon={FolderIcon} size="lg" />} actions={<Button label={t.add} variant="primary" icon={<Icon icon={PlusIcon} />} onClick={() => setAdding(true)} />} />
            ) : (
              <Card padding={1}>
                <List hasDividers density="spacious">
                  {mine.map(item => (
                    <ListItem
                      key={item.id}
                      label={item.title}
                      description={
                        <Text type="supporting" maxLines={1}>
                          {[item.harness?.version ? `v${item.harness.version}` : '', relative(item.harness?.updated_at ?? item.created_at)].filter(Boolean).join(' · ')}
                        </Text>
                      }
                      href={`/app/h/${item.id}`}
                      endContent={<VisibilityControl value={item.visibility} onChange={value => changeVisibility(item, value)} />}
                    />
                  ))}
                </List>
              </Card>
            )}
          </VStack>
          {adding && (
            <Suspense fallback={null}>
              <AddHarness isOpen onOpenChange={setAdding} />
            </Suspense>
          )}
        </LayoutContent>
      }
    />
  );
}
