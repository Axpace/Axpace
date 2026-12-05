-- 공개 외주 페이지: 로그인 없이 열린 의뢰와 작업자 프로필을 볼 수 있다.
-- 지명 의뢰(invited_worker_id)는 의뢰자와 지명된 작업자만 본다.

alter table public.jobs add column invited_worker_id uuid references public.profiles (id) on delete set null;
alter table public.jobs add constraint jobs_invite_not_self check (invited_worker_id is null or invited_worker_id <> requester_id);
create index jobs_invited_idx on public.jobs (invited_worker_id, updated_at desc) where invited_worker_id is not null;

-- 읽기 권한: 공개(지명 아님) 모집 중 의뢰는 누구나, 나머지는 당사자만.
drop policy "open jobs are visible to signed-in users" on public.jobs;
create policy "open public jobs are visible to everyone" on public.jobs
  for select to anon, authenticated using (status = 'open' and invited_worker_id is null);
create policy "parties see their jobs" on public.jobs
  for select to authenticated using (
    requester_id = (select auth.uid()) or worker_id = (select auth.uid()) or invited_worker_id = (select auth.uid())
  );

-- 지명된 작업자도 지원(수락)할 수 있다. 지명 의뢰에는 지명된 사람만 지원할 수 있다.
drop policy "worker offers on open jobs" on public.job_offers;
create policy "worker offers on open jobs" on public.job_offers
  for insert to authenticated with check (
    worker_id = (select auth.uid())
    and status = 'pending'
    and exists (
      select 1 from public.jobs j
      where j.id = job_id and j.status = 'open' and j.requester_id <> (select auth.uid())
        and (j.invited_worker_id is null or j.invited_worker_id = (select auth.uid()))
    )
    and (card_id is null or exists (select 1 from public.env_cards c where c.id = card_id and c.owner_id = (select auth.uid())))
  );

-- 지명 대상은 만든 뒤 바꿀 수 없다.
create or replace function public.jobs_invite_locked()
returns trigger
language plpgsql
set search_path = ''
as $$
begin
  if new.invited_worker_id is distinct from old.invited_worker_id then
    raise exception 'invited worker cannot change';
  end if;
  return new;
end;
$$;
create trigger jobs_invite_locked before update on public.jobs
  for each row execute function public.jobs_invite_locked();
revoke execute on function public.jobs_invite_locked() from public, anon, authenticated;

-- 작업자 프로필: 외주를 받으려는 사람이 올린다.
create table public.worker_profiles (
  user_id uuid primary key references public.profiles (id) on delete cascade,
  headline text not null check (char_length(headline) between 2 and 100),
  bio text not null default '' check (char_length(bio) <= 2000),
  tags text[] not null default '{}' check (cardinality(tags) <= 12),
  card_id uuid references public.env_cards (id) on delete set null,
  rate text not null default '' check (char_length(rate) <= 60),
  available boolean not null default true,
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now()
);
create index worker_profiles_available_idx on public.worker_profiles (updated_at desc) where available;

alter table public.worker_profiles enable row level security;

create policy "worker profiles are public" on public.worker_profiles
  for select to anon, authenticated using (available or user_id = (select auth.uid()));
create policy "owner writes worker profile" on public.worker_profiles
  for all to authenticated
  using (user_id = (select auth.uid()))
  with check (
    user_id = (select auth.uid())
    and (card_id is null or exists (
      select 1 from public.env_cards c where c.id = card_id and c.owner_id = (select auth.uid()) and c.visibility <> 'private'
    ))
  );

create trigger worker_profiles_touch before update on public.worker_profiles
  for each row execute function public.touch_updated_at();
