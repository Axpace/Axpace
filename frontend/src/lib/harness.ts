import {api, send} from './api';
import type {Environment, Visibility} from './types';

/** PUT needs the full listing body; the bundle itself is kept by the server. */
export function setVisibility(item: Environment, visibility: Visibility) {
  const body = {
    title: item.title,
    summary: item.summary,
    category: item.category,
    tools: item.tools ?? [],
    roles: (item as {roles?: string[]}).roles ?? [],
    steps: (item as {steps?: string[]}).steps ?? [],
    use_cases: item.use_cases ?? [],
    public_fields: ['tools', 'roles', 'steps', 'use_cases'],
    visibility,
  };
  return send<Environment>(`/environments/${item.id}`, body, 'PUT');
}

export const removeHarness = (id: string) => api(`/environments/${id}`, {method: 'DELETE'});
