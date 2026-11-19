import {DocumentTextIcon, WrenchScrewdriverIcon} from '@heroicons/react/24/outline';
import {ClickableCard} from '@astryxdesign/core/ClickableCard';
import {VStack, HStack} from '@astryxdesign/core/Stack';
import {Heading, Text} from '@astryxdesign/core/Text';
import {Icon} from '@astryxdesign/core/Icon';
import {Avatar} from '@astryxdesign/core/Avatar';
import {Skeleton} from '@astryxdesign/core/Skeleton';
import {Card} from '@astryxdesign/core/Card';
import {AgentToken, VisibilityIcon} from './bits';
import {t} from '../lib/i18n';
import type {Environment, User} from '../lib/types';

function Count({icon, value, label}: {icon: typeof DocumentTextIcon; value: number; label: string}) {
  return (
    <HStack gap={1} vAlign="center">
      <Icon icon={icon} size="sm" color="secondary" label={label} />
      <Text type="supporting" hasTabularNumbers>
        {value}
      </Text>
    </HStack>
  );
}

export function HarnessCard({item, creator, isOwn}: {item: Environment; creator?: User; isOwn?: boolean}) {
  const files = (item.harness?.files.length ?? 0) + (item.harness ? 1 : 0);
  return (
    <ClickableCard label={item.title} href={`/app/h/${item.id}`} padding={5} height="100%">
      <VStack gap={4} height="100%" justify="between">
        <VStack gap={1}>
          <HStack gap={2} vAlign="center" hAlign="between">
            <Heading level={3} maxLines={1}>
              {item.title}
            </Heading>
            {isOwn && <VisibilityIcon value={item.visibility} />}
          </HStack>
          <Text color="secondary" maxLines={2}>
            {item.summary}
          </Text>
        </VStack>
        <HStack gap={3} vAlign="center" hAlign="between" wrap="wrap">
          <HStack gap={3} vAlign="center">
            <AgentToken agent={item.agent} />
            <Count icon={WrenchScrewdriverIcon} value={item.tools?.length ?? 0} label={t.agent} />
            <Count icon={DocumentTextIcon} value={files} label={t.files} />
          </HStack>
          {creator && <Avatar name={creator.display_name} size="xsm" />}
        </HStack>
      </VStack>
    </ClickableCard>
  );
}

export function CardSkeleton({index}: {index: number}) {
  return (
    <Card padding={5}>
      <VStack gap={3}>
        <Skeleton height={20} width="60%" index={index} />
        <Skeleton height={14} index={index} />
        <Skeleton height={14} width="80%" index={index} />
        <Skeleton height={20} width="40%" index={index} />
      </VStack>
    </Card>
  );
}
