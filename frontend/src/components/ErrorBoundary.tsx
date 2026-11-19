import {Component, type ReactNode} from 'react';
import {ExclamationTriangleIcon} from '@heroicons/react/24/outline';
import {Center} from '@astryxdesign/core/Center';
import {EmptyState} from '@astryxdesign/core/EmptyState';
import {Icon} from '@astryxdesign/core/Icon';
import {Button} from '@astryxdesign/core/Button';
import {t} from '../lib/i18n';

/** Last-resort screen so a render error never leaves a blank page. */
export class ErrorBoundary extends Component<{children: ReactNode}, {failed: boolean}> {
  state = {failed: false};
  static getDerivedStateFromError() {
    return {failed: true};
  }
  render() {
    if (!this.state.failed) return this.props.children;
    return (
      <Center axis="both" minHeight="100dvh" padding={6}>
        <EmptyState title={t.failed} icon={<Icon icon={ExclamationTriangleIcon} size="lg" />} actions={<Button label={t.retry} variant="primary" onClick={() => window.location.reload()} />} />
      </Center>
    );
  }
}
