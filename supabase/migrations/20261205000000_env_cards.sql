-- Axpace v2: 작업환경 카드 공유.
-- 이전 버전 테이블(비어 있음)을 정리하고 새 스키마를 만든다.

drop table if exists public.connections cascade;
drop table if exists public.environments cascade;
drop table if exists public.local_sessions cascade;
drop table if exists public.profiles cascade;

-- 공개 프로필: 가입 시 자동 생성.
create table public.profiles (
  id uuid primary key references auth.users (id) on delete cascade,
  display_name text not null default '' check (char_length(display_name) <= 60),
  created_at timestamptz not null default now()
);

alter table public.profiles enable row level security;

create policy "profiles are readable" on public.profiles
  for select using (true);

create policy "owner updates profile" on public.profiles
  for update using ((select auth.uid()) = id) with check ((select auth.uid()) = id);

create function public.handle_new_user()
returns trigger
language plpgsql
security definer
set search_path = ''
as $$
begin
  insert into public.profiles (id, display_name)
  values (new.id, coalesce(new.raw_user_meta_data ->> 'display_name', split_part(new.email, '@', 1)));
  return new;
end;
$$;

create trigger on_auth_user_created
  after insert on auth.users
  for each row execute function public.handle_new_user();

-- 작업환경 카드. profile 은 스킬이 만든 환경 프로필 JSON(스키마 v1).
create table public.env_cards (
  id uuid primary key default gen_random_uuid(),
  owner_id uuid not null references public.profiles (id) on delete cascade,
  title text not null check (char_length(title) between 1 and 80),
  summary text not null default '' check (char_length(summary) <= 280),
  tags text[] not null default '{}' check (cardinality(tags) <= 12),
  profile jsonb not null check (jsonb_typeof(profile) = 'object' and pg_column_size(profile) <= 65536),
  visibility text not null default 'private' check (visibility in ('public', 'unlisted', 'private')),
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now()
);

create index env_cards_owner_idx on public.env_cards (owner_id, updated_at desc);
create index env_cards_public_idx on public.env_cards (updated_at desc) where visibility = 'public';
create index env_cards_tags_idx on public.env_cards using gin (tags);

alter table public.env_cards enable row level security;

-- 목록 조회는 public 이거나 본인 것만. unlisted 는 get_env_card(id) 로만 열린다.
create policy "public or own cards are listable" on public.env_cards
  for select using (visibility = 'public' or (select auth.uid()) = owner_id);

create policy "owner inserts cards" on public.env_cards
  for insert with check ((select auth.uid()) = owner_id);

create policy "owner updates cards" on public.env_cards
  for update using ((select auth.uid()) = owner_id) with check ((select auth.uid()) = owner_id);

create policy "owner deletes cards" on public.env_cards
  for delete using ((select auth.uid()) = owner_id);

create function public.touch_updated_at()
returns trigger
language plpgsql
set search_path = ''
as $$
begin
  new.updated_at = now();
  return new;
end;
$$;

create trigger env_cards_touch
  before update on public.env_cards
  for each row execute function public.touch_updated_at();

-- ID 를 아는 사람에게 unlisted 카드까지 보여준다.
create function public.get_env_card(card_id uuid)
returns setof public.env_cards
language sql
stable
security definer
set search_path = ''
as $$
  select c.*
  from public.env_cards c
  where c.id = card_id
    and (c.visibility in ('public', 'unlisted') or c.owner_id = (select auth.uid()));
$$;

revoke all on function public.get_env_card(uuid) from public;
grant execute on function public.get_env_card(uuid) to anon, authenticated;
revoke all on function public.handle_new_user() from public, anon, authenticated;
