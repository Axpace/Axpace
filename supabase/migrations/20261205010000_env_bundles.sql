-- 카드에 딸린 공유 번들: 파일(스킬·ADE 설정·훅 스크립트)과 MCP·훅 정의.
-- 직접 조회는 주인만, 받는 사람은 카드 공개 범위를 따르는 RPC 로만 읽는다.

create table public.env_bundles (
  card_id uuid primary key references public.env_cards (id) on delete cascade,
  owner_id uuid not null references public.profiles (id) on delete cascade,
  mcp jsonb not null default '[]' check (jsonb_typeof(mcp) = 'array'),
  hooks jsonb not null default '[]' check (jsonb_typeof(hooks) = 'array'),
  size integer not null default 0 check (size between 0 and 8388608),
  updated_at timestamptz not null default now()
);

create table public.env_bundle_files (
  card_id uuid not null references public.env_bundles (card_id) on delete cascade,
  owner_id uuid not null references public.profiles (id) on delete cascade,
  path text not null check (
    char_length(path) between 3 and 300
    and path ~ '^(skills|ade|hooks)/[A-Za-z0-9._ -]+(/[A-Za-z0-9._ -]+)*$'
    and path !~ '(^|/)\.\.(/|$)'
  ),
  content text not null check (octet_length(content) <= 262144),
  primary key (card_id, path)
);

alter table public.env_bundles enable row level security;
alter table public.env_bundle_files enable row level security;

create policy "owner manages bundle" on public.env_bundles
  for all using ((select auth.uid()) = owner_id) with check (
    (select auth.uid()) = owner_id
    and exists (select 1 from public.env_cards c where c.id = card_id and c.owner_id = (select auth.uid()))
  );

create policy "owner manages bundle files" on public.env_bundle_files
  for all using ((select auth.uid()) = owner_id) with check (
    (select auth.uid()) = owner_id
    and exists (select 1 from public.env_cards c where c.id = card_id and c.owner_id = (select auth.uid()))
  );

-- 카드를 볼 수 있는 사람이면 번들도 읽을 수 있다 (public, unlisted, 또는 주인).
create function public.can_read_card(card_id uuid)
returns boolean
language sql
stable
security definer
set search_path = ''
as $$
  select exists (
    select 1 from public.env_cards c
    where c.id = card_id
      and (c.visibility in ('public', 'unlisted') or c.owner_id = (select auth.uid()))
  );
$$;

-- 번들 요약: MCP·훅 정의와 파일 목록(내용 제외).
create function public.get_env_bundle(card_id uuid)
returns jsonb
language sql
stable
security definer
set search_path = ''
as $$
  select case when public.can_read_card(card_id) then (
    select jsonb_build_object(
      'mcp', b.mcp,
      'hooks', b.hooks,
      'size', b.size,
      'files', coalesce((
        select jsonb_agg(jsonb_build_object('path', f.path, 'size', octet_length(f.content)) order by f.path)
        from public.env_bundle_files f where f.card_id = b.card_id
      ), '[]'::jsonb)
    )
    from public.env_bundles b where b.card_id = get_env_bundle.card_id
  ) end;
$$;

-- 받는 사람의 에이전트가 파일을 내려받는 곳. prefix 로 스킬 하나만 받을 수 있다.
create function public.get_bundle_files(card_id uuid, prefix text default '')
returns table (path text, content text)
language sql
stable
security definer
set search_path = ''
as $$
  select f.path, f.content
  from public.env_bundle_files f
  where f.card_id = get_bundle_files.card_id
    and public.can_read_card(get_bundle_files.card_id)
    and starts_with(f.path, coalesce(prefix, ''))
  order by f.path;
$$;

revoke all on function public.can_read_card(uuid) from public;
revoke all on function public.get_env_bundle(uuid) from public;
revoke all on function public.get_bundle_files(uuid, text) from public;
grant execute on function public.get_env_bundle(uuid) to anon, authenticated;
grant execute on function public.get_bundle_files(uuid, text) to anon, authenticated;
grant execute on function public.can_read_card(uuid) to anon, authenticated;
