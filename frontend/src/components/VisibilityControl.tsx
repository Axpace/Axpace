import {SegmentedControl, SegmentedControlItem} from '@astryxdesign/core/SegmentedControl';
import {Icon} from '@astryxdesign/core/Icon';
import {VISIBILITY} from './bits';
import {t} from '../lib/i18n';
import type {Visibility} from '../lib/types';

export function VisibilityControl({value, onChange, isDisabled}: {value: Visibility; onChange: (value: Visibility) => void; isDisabled?: boolean}) {
  return (
    <SegmentedControl label={t.visibility} value={value} onChange={next => onChange(next as Visibility)} isDisabled={isDisabled}>
      {(Object.keys(VISIBILITY) as Visibility[]).map(key => (
        <SegmentedControlItem key={key} value={key} label={t[key]} isLabelHidden icon={<Icon icon={VISIBILITY[key].icon} />} />
      ))}
    </SegmentedControl>
  );
}
