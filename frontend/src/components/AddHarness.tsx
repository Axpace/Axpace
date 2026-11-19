import {ArrowDownTrayIcon, KeyIcon, ChatBubbleLeftEllipsisIcon} from '@heroicons/react/24/outline';
import {Dialog, DialogHeader} from '@astryxdesign/core/Dialog';
import {VStack, HStack, StackItem} from '@astryxdesign/core/Stack';
import {Text} from '@astryxdesign/core/Text';
import {Icon} from '@astryxdesign/core/Icon';
import {Button} from '@astryxdesign/core/Button';
import {CodeBlock} from '@astryxdesign/core/CodeBlock';
import {useToast} from '@astryxdesign/core/Toast';
import {download} from '../lib/api';
import {t} from '../lib/i18n';

function Step({index, icon, label, children}: {index: number; icon: typeof KeyIcon; label: string; children: React.ReactNode}) {
  return (
    <HStack gap={3} vAlign="start">
      <VStack gap={1} hAlign="center" width={40}>
        <Icon icon={icon} size="lg" color="accent" />
        <Text type="supporting" hasTabularNumbers>
          {index}
        </Text>
      </VStack>
      <StackItem size="fill">
        <VStack gap={2}>
          <Text type="label" weight="semibold">
            {label}
          </Text>
          {children}
        </VStack>
      </StackItem>
    </HStack>
  );
}

/** Skill → token → request: the same three steps upload and set up a harness. */
export function AgentSteps({prompt}: {prompt: string}) {
  const toast = useToast();
  return (
    <VStack gap={5}>
      <Step index={1} icon={ArrowDownTrayIcon} label={t.step1}>
        <HStack>
          <Button
            label={t.skill}
            icon={<Icon icon={ArrowDownTrayIcon} />}
            clickAction={() => download('/skills/axpace-harness.zip', 'axpace-harness.zip').catch(() => void toast({body: t.failed, type: 'error'}))}
          />
        </HStack>
      </Step>
      <Step index={2} icon={KeyIcon} label={t.step2}>
        <HStack>
          <Button label={t.agents} icon={<Icon icon={KeyIcon} />} href="/app/agents" />
        </HStack>
      </Step>
      <Step index={3} icon={ChatBubbleLeftEllipsisIcon} label={t.step3}>
        <CodeBlock code={prompt} width="100%" isWrapped />
      </Step>
    </VStack>
  );
}

export function AddHarness({isOpen, onOpenChange}: {isOpen: boolean; onOpenChange: (open: boolean) => void}) {
  return (
    <Dialog isOpen={isOpen} onOpenChange={onOpenChange} width={480}>
      <DialogHeader title={t.add} onOpenChange={onOpenChange} />
      <VStack padding={6}>
        <AgentSteps prompt={t.addPrompt} />
      </VStack>
    </Dialog>
  );
}
