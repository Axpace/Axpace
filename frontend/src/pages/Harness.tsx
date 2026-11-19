import {useState} from 'react';
import {
  ArrowLeftIcon, DocumentTextIcon, FolderIcon, WrenchScrewdriverIcon, ClipboardDocumentIcon,
  ArrowDownTrayIcon, TrashIcon, ExclamationTriangleIcon, ClockIcon,
} from '@heroicons/react/24/outline';
import {Layout, LayoutContent} from '@astryxdesign/core/Layout';
import {VStack, HStack, StackItem} from '@astryxdesign/core/Stack';
import {Heading, Text} from '@astryxdesign/core/Text';
import {IconButton} from '@astryxdesign/core/IconButton';
import {Icon} from '@astryxdesign/core/Icon';
import {Avatar} from '@astryxdesign/core/Avatar';
import {TabList, Tab} from '@astryxdesign/core/TabList';
import {Markdown} from '@astryxdesign/core/Markdown';
import {CodeBlock} from '@astryxdesign/core/CodeBlock';
import {List, ListItem} from '@astryxdesign/core/List';
import {Card} from '@astryxdesign/core/Card';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {Skeleton} from '@astryxdesign/core/Skeleton';
import {Token} from '@astryxdesign/core/Token';
import {Button} from '@astryxdesign/core/Button';
import {AgentToken, VisibilityIcon, useCopy} from '../components/bits';
import {AgentSteps} from '../components/AddHarness';
import {VisibilityControl} from '../components/VisibilityControl';
import {useHarnessActions} from '../components/useHarnessActions';
import {useResource} from '../lib/data';
import {useAuth} from '../lib/auth';
import {saveBlob} from '../lib/api';
import {documentBody, languageOf} from '../lib/text';
import {navigate} from '../lib/router';
import {relative, t} from '../lib/i18n';
import type {Environment} from '../lib/types';

type View = 'document' | 'files' | 'setup';

export function Harness({id}: {id: string}) {
  const {user} = useAuth();
  const {data, error, setData, reload} = useResource<Environment>(`/environments/${encodeURIComponent(id)}`);
  const [view, setView] = useState<View>('document');
  const [file, setFile] = useState(0);
  const copy = useCopy();
  const {changeVisibility, askDelete, dialog} = useHarnessActions(
    item => setData(current => (current ? {...current, visibility: item.visibility} : current)),
    () => navigate('/app/mine', true),
  );

  if (error)
    return (
      <EmptyState
        title={t.notFound}
        icon={<Icon icon={ExclamationTriangleIcon} size="lg" />}
        actions={
          <HStack gap={2}>
            <Button label={t.retry} onClick={reload} />
            <Button label={t.browse} variant="primary" href="/app" />
          </HStack>
        }
      />
    );

  const harness = data?.harness;
  const files = harness?.document ? [{path: 'HARNESS.md', text: harness.document}, ...harness.files.filter(f => f.text !== undefined)] : [];
  const isOwn = data?.creator_id === user?.id;
  const selected = files[Math.min(file, files.length - 1)];

  return (
    <Layout
      contentWidth={1000}
      content={
        <LayoutContent padding={6}>
          {!data ? (
            <VStack gap={4}>
              <Skeleton height={36} width="50%" />
              <Skeleton height={18} width="80%" />
              <Skeleton height={320} />
            </VStack>
          ) : (
            <VStack gap={6}>
              <VStack gap={4}>
                <HStack gap={2} vAlign="center">
                  <IconButton label={t.back} tooltip={t.back} icon={<Icon icon={ArrowLeftIcon} />} variant="ghost" onClick={() => (history.length > 1 ? history.back() : navigate('/app'))} />
                  <StackItem size="fill">
                    <Heading level={1} maxLines={2}>
                      {data.title}
                    </Heading>
                  </StackItem>
                </HStack>
                <Text color="secondary">{data.summary}</Text>
                <HStack gap={3} vAlign="center" wrap="wrap">
                  {data.creator && (
                    <HStack gap={2} vAlign="center">
                      <Avatar name={data.creator.display_name} size="sm" />
                      <Text type="label">{data.creator.display_name}</Text>
                    </HStack>
                  )}
                  <AgentToken agent={data.agent} />
                  <Token size="sm" label={data.category} />
                  {harness?.version && <Token size="sm" label={`v${harness.version}`} description={t.version} />}
                  {harness?.updated_at && (
                    <HStack gap={1} vAlign="center">
                      <Icon icon={ClockIcon} size="sm" color="secondary" label={t.updated} />
                      <Text type="supporting">{relative(harness.updated_at)}</Text>
                    </HStack>
                  )}
                  {!isOwn && <VisibilityIcon value={data.visibility} />}
                </HStack>
                <HStack gap={3} vAlign="center" hAlign="between" wrap="wrap">
                  <HStack gap={2} vAlign="center">
                  {harness && <Button label={t.setup} variant="primary" icon={<Icon icon={WrenchScrewdriverIcon} />} onClick={() => setView('setup')} />}
                  <IconButton label={t.copyId} tooltip={t.copyId} icon={<Icon icon={ClipboardDocumentIcon} />} onClick={() => copy(data.id)} />
                  {harness?.document && (
                    <IconButton
                      label={t.download}
                      tooltip={`${t.download} · HARNESS.md`}
                      icon={<Icon icon={ArrowDownTrayIcon} />}
                      onClick={() => saveBlob(new Blob([harness.document ?? ''], {type: 'text/markdown'}), 'HARNESS.md')}
                    />
                  )}
                  </HStack>
                  {isOwn && (
                    <HStack gap={2} vAlign="center">
                      <VisibilityControl value={data.visibility} onChange={value => changeVisibility(data, value)} />
                      <IconButton label={t.delete} tooltip={t.delete} icon={<Icon icon={TrashIcon} />} variant="ghost" onClick={() => askDelete(data)} />
                    </HStack>
                  )}
                </HStack>
              </VStack>
              {!harness ? (
                <EmptyState title={t.empty} icon={<Icon icon={DocumentTextIcon} size="lg" />} />
              ) : (
                <VStack gap={4}>
                  <TabList value={view} onChange={value => setView(value as View)} hasDivider role="tablist">
                    <Tab value="document" label={t.document} icon={<Icon icon={DocumentTextIcon} />} />
                    <Tab value="files" label={t.files} icon={<Icon icon={FolderIcon} />} endContent={<Text type="supporting">{files.length}</Text>} />
                    <Tab value="setup" label={t.setup} icon={<Icon icon={WrenchScrewdriverIcon} />} />
                  </TabList>
                  {view === 'document' && <Markdown headingLevelStart={2} contentWidth="100%">{documentBody(harness.document ?? '', data.title)}</Markdown>}
                  {view === 'files' && (
                    <HStack gap={4} wrap="wrap" vAlign="start">
                      <Card padding={1} width={240}>
                        <List density="compact">
                          {files.map((entry, index) => (
                            <ListItem
                              key={entry.path}
                              label={entry.path}
                              startContent={<Icon icon={DocumentTextIcon} size="sm" color="secondary" />}
                              isSelected={entry === selected}
                              onClick={() => setFile(index)}
                            />
                          ))}
                        </List>
                      </Card>
                      <StackItem size="fill">
                        {selected && <CodeBlock title={selected.path} code={selected.text ?? ''} language={languageOf(selected.path)} width="100%" maxHeight={560} isWrapped />}
                      </StackItem>
                    </HStack>
                  )}
                  {view === 'setup' && (
                    <Card padding={6}>
                      <AgentSteps prompt={t.setupPrompt(data.id)} />
                    </Card>
                  )}
                </VStack>
              )}
            </VStack>
          )}
          {dialog}
        </LayoutContent>
      }
    />
  );
}
