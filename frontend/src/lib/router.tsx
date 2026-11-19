import {useSyncExternalStore, type AnchorHTMLAttributes, type Ref} from 'react';

const listeners = new Set<() => void>();
const notify = () => listeners.forEach(listener => listener());
if (typeof window !== 'undefined') window.addEventListener('popstate', notify);

export function navigate(to: string, replace = false) {
  window.history[replace ? 'replaceState' : 'pushState'](null, '', to);
  notify();
  if (!replace) window.scrollTo(0, 0);
}

const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => listeners.delete(listener);
};

export function useLocation() {
  const href = useSyncExternalStore(subscribe, () => window.location.pathname + window.location.search);
  const url = new URL(href, window.location.origin);
  return {path: url.pathname.replace(/\/+$/, '') || '/', query: url.searchParams};
}

/** Same-origin links navigate without reloading; modified clicks keep browser behaviour. */
export function RouterLink({href = '', onClick, target, ref, ...rest}: AnchorHTMLAttributes<HTMLAnchorElement> & {ref?: Ref<HTMLAnchorElement>}) {
  return (
    <a
      ref={ref}
      href={href}
      target={target}
      {...rest}
      onClick={event => {
        onClick?.(event);
        if (event.defaultPrevented || target === '_blank' || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
        if (!href.startsWith('/') || href.startsWith('//') || href.startsWith('/api/')) return;
        event.preventDefault();
        navigate(href);
      }}
    />
  );
}
