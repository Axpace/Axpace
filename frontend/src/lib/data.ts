import {useCallback, useEffect, useState} from 'react';
import {api} from './api';

/** Small fetch hook: data, error, and a reload function. */
export function useResource<T>(path: string | null) {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState<Error | null>(null);
  const [version, setVersion] = useState(0);
  useEffect(() => {
    if (!path) return;
    let live = true;
    setError(null);
    api<T>(path)
      .then(value => live && setData(value))
      .catch(reason => live && setError(reason as Error));
    return () => {
      live = false;
    };
  }, [path, version]);
  const reload = useCallback(() => setVersion(value => value + 1), []);
  return {data, error, reload, setData};
}
