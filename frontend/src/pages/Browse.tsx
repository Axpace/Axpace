import {lazy, Suspense, useMemo, useState} from 'react';
import {MagnifyingGlassIcon, ArrowsUpDownIcon, Squares2X2Icon, PlusIcon} from '@heroicons/react/24/outline';
import {Layout, LayoutContent} from '@astryxdesign/core/Layout';
import {VStack, HStack, StackItem} from '@astryxdesign/core/Stack';
import {TextInput} from '@astryxdesign/core/TextInput';
import {ToggleButton, ToggleButtonGroup} from '@astryxdesign/core/ToggleButton';
import {OverflowList} from '@astryxdesign/core/OverflowList';
import {DropdownMenu} from '@astryxdesign/core/DropdownMenu';
import {IconButton} from '@astryxdesign/core/IconButton';
import {Grid} from '@astryxdesign/core/Grid';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {Icon} from '@astryxdesign/core/Icon';
import {Button} from '@astryxdesign/core/Button';
import {CardSkeleton, HarnessCard} from '../components/HarnessCard';
import {useResource} from '../lib/data';
import {useAuth} from '../lib/auth';
import {t} from '../lib/i18n';
import type {Catalog} from '../lib/types';

const AddHarness = lazy(() => import('../components/AddHarness').then(m => ({default: m.AddHarness})));

type Sort = 'newest' | 'az';

export function Browse() {
  const {user} = useAuth();
  const {data, error, reload} = useResource<Catalog>('/catalog');
  const [search, setSearch] = useState('');
  const [category, setCategory] = useState('');
  const [sort, setSort] = useState<Sort>('newest');
  const [adding, setAdding] = useState(false);

  const listed = useMemo(() => (data?.environments ?? []).filter(item => item.visibility === 'public' || item.creator_id === user?.id), [data, user]);
  const categories = useMemo(() => [...new Set(listed.map(item => item.category))].sort(), [listed]);
  const people = useMemo(() => new Map((data?.profiles ?? []).map(profile => [profile.id, profile])), [data]);
  const shown = useMemo(() => {
    const query = search.trim().toLowerCase();
    const items = listed.filter(
      item =>
        (!category || item.category === category) &&
        (!query || [item.title, item.summary, ...(item.tools ?? []), ...(item.tags ?? [])].some(text => text.toLowerCase().includes(query))),
    );
    return items.sort((a, b) => (sort === 'az' ? a.title.localeCompare(b.title) : (b.created_at ?? '').localeCompare(a.created_at ?? '')));
  }, [listed, category, search, sort]);
  const filters = ['', ...categories];

  return (
    <Layout
      contentWidth={1200}
      content={
        <LayoutContent padding={6}>
          <VStack gap={6}>
            <HStack gap={3} vAlign="center">
              <StackItem size="fill">
                <TextInput label={t.search} isLabelHidden placeholder={t.search} value={search} onChange={setSearch} startIcon={MagnifyingGlassIcon} size="lg" hasClear type="search" />
              </StackItem>
              <IconButton label={t.add} tooltip={t.add} icon={<Icon icon={PlusIcon} />} variant="primary" size="lg" onClick={() => setAdding(true)} />
            </HStack>
            <HStack gap={3} vAlign="center">
              <StackItem size="fill">
                <VStack>
                  <ToggleButtonGroup label={t.search} value={category} onChange={value => setCategory(value ?? '')}>
                    <OverflowList
                      gap={1}
                      behavior="observeParent"
                      overflowRenderer={overflow => (
                        <DropdownMenu
                          button={{label: `+${overflow.length}`, variant: 'ghost'}}
                          items={overflow.map(({index}) => ({label: filters[index] || t.all, onClick: () => setCategory(filters[index])}))}
                        />
                      )}>
                      {filters.map(value => (
                        <ToggleButton key={value || 'all'} label={value || t.all} value={value} icon={value ? undefined : <Icon icon={Squares2X2Icon} />} />
                      ))}
                    </OverflowList>
                  </ToggleButtonGroup>
                </VStack>
              </StackItem>
              <DropdownMenu
                alignment="end"
                hasChevron={false}
                items={[
                  {label: t.newest, onClick: () => setSort('newest')},
                  {label: t.az, onClick: () => setSort('az')},
                ]}
                renderTrigger={props => <IconButton {...props} label={t.sort} tooltip={`${t.sort} · ${sort === 'az' ? t.az : t.newest}`} icon={<Icon icon={ArrowsUpDownIcon} />} variant="ghost" />}
              />
            </HStack>
            {error ? (
              <EmptyState title={t.failed} icon={<Icon icon={MagnifyingGlassIcon} size="lg" />} actions={<Button label={t.retry} onClick={reload} />} />
            ) : !data ? (
              <Grid columns={{minWidth: 300}} gap={4}>
                {[0, 1, 2, 3, 4, 5].map(index => (
                  <CardSkeleton key={index} index={index} />
                ))}
              </Grid>
            ) : shown.length === 0 ? (
              <EmptyState
                title={listed.length ? t.noResults : t.empty}
                icon={<Icon icon={listed.length ? MagnifyingGlassIcon : Squares2X2Icon} size="lg" />}
                actions={listed.length ? undefined : <Button label={t.add} variant="primary" icon={<Icon icon={PlusIcon} />} onClick={() => setAdding(true)} />}
              />
            ) : (
              <Grid columns={{minWidth: 300}} gap={4}>
                {shown.map(item => (
                  <HarnessCard key={item.id} item={item} creator={people.get(item.creator_id)} isOwn={item.creator_id === user?.id} />
                ))}
              </Grid>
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
