import type {CSSProperties} from 'react';

const mark: CSSProperties = {display: 'block', flexShrink: 0};

export function Logo({size = 24}: {size?: number}) {
  return <img src="/favicon.svg" width={size} height={size} alt="" style={mark} />;
}
