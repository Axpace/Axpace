export type User = {
  id: string;
  email: string;
  display_name: string;
  bio?: string;
  avatar_url?: string;
};
export type Environment = {
  id: string;
  creator_id: string;
  title: string;
  summary: string;
  category: string;
  tools: string[];
  roles: string[];
  steps: string[];
  use_cases: string[];
  public_fields: string[];
  cover_color: string;
  configuration?: Record<string, unknown> | null;
  created_at?: string;
};
export type Product = {
  id: string;
  creator_id: string;
  environment_id: string;
  agent_id?: string | null;
  connection_id?: string | null;
  title: string;
  description: string;
  price_usd: number;
  delivery_days: number;
  execution_mode: "openai" | "external" | "manual";
  review_required: boolean;
  revision_limit: number;
  input_requirements: string;
};
export type Agent = {
  id: string;
  name: string;
  model: string;
  instructions: string;
  config: Record<string, unknown>;
};
export type Connection = {
  id: string;
  name: string;
  last_seen_at?: string;
  created_at?: string;
  revoked: boolean;
};
export type Attachment = {
  id: string;
  name?: string;
  filename?: string;
  size?: number;
  kind?: string;
};
export type RequiredAction =
  | {
      type: "function_call";
      call_id: string;
      turn_id: string;
      name: string;
      arguments: unknown;
    }
  | { type: "environment_connection"; environment_id: string }
  | {
      type: "computer_use_approval_request";
      request_id: string;
      turn_id: string;
      request:
        | { type: "browser_origin_access"; origin: string; reason?: string }
        | {
            type: "browser_authentication";
            credential_origin?: string;
            reason?: string;
            fields: {
              id: string;
              label: string;
              required: boolean;
              type: string;
            }[];
            options: { id: string; label: string; field_ids: string[] }[];
          };
    };
export type Run = {
  id: string;
  status: string;
  started_at?: string;
  created_at?: string;
  finished_at?: string;
  error?: string;
  session_id?: string;
  turn_id?: string;
  progress?: number;
  actions?: RequiredAction[];
  environment?: {
    type: string;
    id?: string;
    remote_url?: string;
    workspace_directory?: string;
  };
};
export type Delivery = {
  id: string;
  text: string;
  created_at?: string;
  published: boolean;
  file_ids?: string[];
};
export type Order = {
  id: string;
  buyer_id: string;
  creator_id: string;
  brief: string;
  status: string;
  product_snapshot: Product;
  revision_count: number;
  created_at: string;
  updated_at?: string;
  error?: string;
  input_file_ids?: string[];
  runs?: Run[];
  deliveries?: Delivery[];
  events?: { id: string; kind: string; text?: string; created_at: string }[];
  files?: Attachment[];
};
export type Catalog = {
  environments: Environment[];
  profiles: User[];
  products: Product[];
};
export type Health = {
  managed_execution?: boolean;
  max_file_bytes?: number;
  configured?: boolean;
  ready?: boolean;
  status?: string;
  detail?: string;
  missing?: string[];
  supabase_configured?: boolean;
};
