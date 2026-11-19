export type Visibility = 'public' | 'unlisted' | 'private';

export type User = {id: string; email?: string; display_name: string; bio?: string};

export type HarnessFile = {path: string; bytes?: number; text?: string};

export type Environment = {
  id: string;
  creator_id: string;
  title: string;
  summary: string;
  category: string;
  created_at?: string;
  visibility: Visibility;
  agent?: string;
  tools?: string[];
  tags?: string[];
  use_cases?: string[];
  harness?: {format?: string; version?: number; updated_at?: string; document?: string; files: HarnessFile[]};
  creator?: User;
};

export type Catalog = {environments: Environment[]; profiles: User[]};

export type Connection = {id: string; name: string; revoked: boolean; last_seen_at?: string | null; created_at: string; token?: string};
