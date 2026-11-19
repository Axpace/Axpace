import {ArrowUpTrayIcon, ShareIcon, ArrowDownTrayIcon, ArrowRightIcon} from '@heroicons/react/24/outline';
import {Layout, LayoutContent} from '@astryxdesign/core/Layout';
import {VStack, HStack} from '@astryxdesign/core/Stack';
import {Heading, Text} from '@astryxdesign/core/Text';
import {Button} from '@astryxdesign/core/Button';
import {Card} from '@astryxdesign/core/Card';
import {Grid} from '@astryxdesign/core/Grid';
import {Icon} from '@astryxdesign/core/Icon';
import {IconButton} from '@astryxdesign/core/IconButton';
import {LanguageIcon} from '@heroicons/react/24/outline';
import {Logo} from '../components/Logo';
import {t, toggleLanguage} from '../lib/i18n';

const STEPS = [
  {icon: ArrowUpTrayIcon, label: () => t.stepExport},
  {icon: ShareIcon, label: () => t.stepShare},
  {icon: ArrowDownTrayIcon, label: () => t.stepSetup},
];

export function Landing() {
  return (
    <Layout
      height="auto"
      content={
        <LayoutContent padding={6} isScrollable={false}>
          <VStack gap={10} hAlign="center" paddingBlock={10}>
            <HStack width="100%" hAlign="end">
              <IconButton label={t.language} tooltip={t.language} icon={<Icon icon={LanguageIcon} />} variant="ghost" onClick={toggleLanguage} />
            </HStack>
            <VStack gap={6} hAlign="center">
              <Logo size={64} />
              <VStack gap={3} hAlign="center">
                <Heading level={1} type="display-2" justify="center">
                  Axpace
                </Heading>
                <Text type="large" color="secondary" justify="center" textWrap="balance">
                  {t.tagline}
                </Text>
              </VStack>
              <HStack gap={3} wrap="wrap" hAlign="center">
                <Button label={t.signUp} variant="primary" size="lg" href="/auth/signup" endContent={<Icon icon={ArrowRightIcon} size="sm" color="inherit" />} />
                <Button label={t.signIn} size="lg" href="/auth/login" />
              </HStack>
            </VStack>
            <Grid columns={{minWidth: 160, max: 3}} gap={4} maxWidth={720} width="100%">
              {STEPS.map((step, index) => (
                <Card key={index} padding={6}>
                  <VStack gap={3} hAlign="center">
                    <Icon icon={step.icon} size="lg" color="accent" />
                    <Text type="label" weight="semibold">
                      {step.label()}
                    </Text>
                  </VStack>
                </Card>
              ))}
            </Grid>
          </VStack>
        </LayoutContent>
      }
    />
  );
}
