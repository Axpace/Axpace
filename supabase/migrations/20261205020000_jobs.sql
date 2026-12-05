-- 외주 1차: 의뢰 → 지원 → 배정 → 실행 → 전달 → 검수. 결제 없음(금액은 표시만).

create table public.jobs (
  id uuid primary key default gen_random_uuid(),
  requester_id uuid not null references public.profiles (id) on delete cascade,
  title text not null check (char_length(title) between 2 and 120),
  description text not null check (char_length(description) between 10 and 8000),
  acceptance text not null default '' check (char_length(acceptance) <= 4000),
  kind text not null check (kind in ('repo', 'files')),
  repo_url text not null default '' check (
    repo_url = '' or repo_url ~ '^https://(github\.com|gitlab\.com|bitbucket\.org)/[A-Za-z0-9._-]+/[A-Za-z0-9._-]+(\.git)?/?$'
  ),
  base_branch text not null default '' check (base_branch ~ '^[A-Za-z0-9._/-]{0,100}$'),
  budget_krw integer check (budget_krw is null or budget_krw between 0 and 100000000),
  deadline date,
  tags text[] not null default '{}' check (cardinality(tags) <= 10),
  status text not null default 'open' check (status in ('open', 'assigned', 'running', 'delivered', 'accepted', 'cancelled')),
  worker_id uuid references public.profiles (id) on delete set null,
  revision_note text not null default '' check (char_length(revision_note) <= 4000),
  revisions integer not null default 0 check (revisions between 0 and 5),
  created_at timestamptz not null default now(),
  updated_at timestamptz not null default now(),
  check (kind <> 'repo' or repo_url <> '')
);

create index jobs_open_idx on public.jobs (created_at desc) where status = 'open';
create index jobs_requester_idx on public.jobs (requester_id, updated_at desc);
create index jobs_worker_idx on public.jobs (worker_id, updated_at desc);

create table public.job_offers (
  id uuid primary key default gen_random_uuid(),
  job_id uuid not null references public.jobs (id) on delete cascade,
  worker_id uuid not null references public.profiles (id) on delete cascade,
  card_id uuid references public.env_cards (id) on delete set null,
  message text not null default '' check (char_length(message) <= 2000),
  status text not null default 'pending' check (status in ('pending', 'accepted', 'declined', 'withdrawn')),
  created_at timestamptz not null default now(),
  unique (job_id, worker_id)
);

create table public.job_deliveries (
  id uuid primary key default gen_random_uuid(),
  job_id uuid not null references public.jobs (id) on delete cascade,
  worker_id uuid not null references public.profiles (id) on delete cascade,
  agent text not null check (char_length(agent) <= 40),
  isolation text not null check (isolation in ('folder', 'container')),
  summary text not null default '' check (char_length(summary) <= 8000),
  changed_files text[] not null default '{}' check (cardinality(changed_files) <= 2000),
  branch_url text not null default '' check (char_length(branch_url) <= 500),
  files text[] not null default '{}' check (cardinality(files) <= 500),
  log_excerpt text not null default '' check (char_length(log_excerpt) <= 20000),
  created_at timestamptz not null default now()
);

create index job_deliveries_job_idx on public.job_deliveries (job_id, created_at desc);

alter table public.jobs enable row level security;
alter table public.job_offers enable row level security;
alter table public.job_deliveries enable row level security;

-- 같은 행에서 바뀌면 안 되는 값을 지킨다: 주인·종류·저장소는 고정, 상태 전이는 역할별로만.
create function public.jobs_guard()
returns trigger
language plpgsql
set search_path = ''
as $$
declare
  me uuid := (select auth.uid());
begin
  new.updated_at = now();
  if tg_op = 'INSERT' then
    new.status := 'open';
    new.worker_id := null;
    new.revisions := 0;
    new.revision_note := '';
    return new;
  end if;
  if new.requester_id <> old.requester_id or new.kind <> old.kind or new.repo_url <> old.repo_url then
    raise exception 'requester, kind and repo cannot change';
  end if;
  if me is null then
    return new; -- service role / SQL editor
  end if;
  if me = old.requester_id then
    -- 의뢰자: 내용 수정(open 일 때), 배정, 검수(승인/수정 요청), 취소
    if new.status is distinct from old.status and not (
      (old.status = 'open' and new.status in ('assigned', 'cancelled')) or
      (old.status in ('assigned', 'running') and new.status = 'cancelled') or
      (old.status = 'delivered' and new.status in ('accepted', 'assigned'))
    ) then
      raise exception 'invalid status change % -> % for requester', old.status, new.status;
    end if;
    if old.status = 'delivered' and new.status = 'assigned' then
      new.revisions := old.revisions + 1;
    else
      new.revisions := old.revisions;
    end if;
    if new.status = 'assigned' and old.status = 'open' then
      if new.worker_id is null or not exists (
        select 1 from public.job_offers o where o.job_id = new.id and o.worker_id = new.worker_id and o.status = 'pending'
      ) then
        raise exception 'worker must have a pending offer';
      end if;
    elsif new.worker_id is distinct from old.worker_id then
      raise exception 'worker cannot change';
    end if;
    if old.status <> 'open' and (new.title <> old.title or new.description <> old.description or new.acceptance <> old.acceptance) then
      raise exception 'job content is locked after assignment';
    end if;
    return new;
  elsif me = old.worker_id then
    -- 작업자: 실행 시작, 전달만. 나머지 값은 그대로.
    if not (
      (old.status = 'assigned' and new.status = 'running') or
      (old.status in ('assigned', 'running') and new.status = 'delivered') or
      new.status = old.status
    ) then
      raise exception 'invalid status change % -> % for worker', old.status, new.status;
    end if;
    if (new.title, new.description, new.acceptance, new.base_branch, new.budget_krw, new.deadline, new.tags, new.worker_id, new.revision_note, new.revisions)
       is distinct from
       (old.title, old.description, old.acceptance, old.base_branch, old.budget_krw, old.deadline, old.tags, old.worker_id, old.revision_note, old.revisions) then
      raise exception 'worker can only change status';
    end if;
    return new;
  end if;
  raise exception 'not allowed';
end;
$$;

create trigger jobs_guard before insert or update on public.jobs
  for each row execute function public.jobs_guard();

-- 배정되면 다른 지원은 거절 처리.
create function public.jobs_after_assign()
returns trigger
language plpgsql
security definer
set search_path = ''
as $$
begin
  if new.status = 'assigned' and old.status = 'open' then
    update public.job_offers set status = case when worker_id = new.worker_id then 'accepted' else 'declined' end
    where job_id = new.id and status = 'pending';
  end if;
  return new;
end;
$$;

create trigger jobs_after_assign after update on public.jobs
  for each row execute function public.jobs_after_assign();

create policy "open jobs are visible to signed-in users" on public.jobs
  for select to authenticated using (
    status = 'open' or requester_id = (select auth.uid()) or worker_id = (select auth.uid())
  );
create policy "requester creates jobs" on public.jobs
  for insert to authenticated with check (requester_id = (select auth.uid()));
create policy "requester or worker updates job" on public.jobs
  for update to authenticated using (requester_id = (select auth.uid()) or worker_id = (select auth.uid()));
create policy "requester deletes open job" on public.jobs
  for delete to authenticated using (requester_id = (select auth.uid()) and status in ('open', 'cancelled'));

create policy "offer visible to its worker and the requester" on public.job_offers
  for select to authenticated using (
    worker_id = (select auth.uid())
    or exists (select 1 from public.jobs j where j.id = job_id and j.requester_id = (select auth.uid()))
  );
create policy "worker offers on open jobs" on public.job_offers
  for insert to authenticated with check (
    worker_id = (select auth.uid())
    and status = 'pending'
    and exists (select 1 from public.jobs j where j.id = job_id and j.status = 'open' and j.requester_id <> (select auth.uid()))
    and (card_id is null or exists (select 1 from public.env_cards c where c.id = card_id and c.owner_id = (select auth.uid())))
  );
create policy "worker withdraws own offer" on public.job_offers
  for update to authenticated using (worker_id = (select auth.uid()) and status = 'pending')
  with check (worker_id = (select auth.uid()) and status = 'withdrawn');

create policy "delivery visible to job parties" on public.job_deliveries
  for select to authenticated using (
    exists (select 1 from public.jobs j where j.id = job_id and (j.requester_id = (select auth.uid()) or j.worker_id = (select auth.uid())))
  );
create policy "assigned worker delivers" on public.job_deliveries
  for insert to authenticated with check (
    worker_id = (select auth.uid())
    and exists (select 1 from public.jobs j where j.id = job_id and j.worker_id = (select auth.uid()) and j.status in ('assigned', 'running'))
  );

-- 입력 파일(의뢰자 → 작업자)과 결과 파일(작업자 → 의뢰자). 경로 첫 폴더는 job id.
insert into storage.buckets (id, name, public, file_size_limit)
values ('job-inputs', 'job-inputs', false, 52428800), ('job-outputs', 'job-outputs', false, 52428800)
on conflict (id) do nothing;

create function public.job_role(job uuid)
returns text
language sql
stable
security definer
set search_path = ''
as $$
  select case
    when j.requester_id = (select auth.uid()) then 'requester'
    when j.worker_id = (select auth.uid()) then 'worker'
  end
  from public.jobs j where j.id = job;
$$;
revoke all on function public.job_role(uuid) from public;
grant execute on function public.job_role(uuid) to authenticated;

create function public.job_id_of(object_name text)
returns uuid
language sql
immutable
set search_path = ''
as $$
  select case when split_part(object_name, '/', 1) ~ '^[0-9a-f-]{36}$' then split_part(object_name, '/', 1)::uuid end;
$$;

create policy "job inputs: requester writes while open/assigned" on storage.objects
  for insert to authenticated with check (
    bucket_id = 'job-inputs' and public.job_role(public.job_id_of(name)) = 'requester'
  );
create policy "job inputs: requester deletes" on storage.objects
  for delete to authenticated using (
    bucket_id = 'job-inputs' and public.job_role(public.job_id_of(name)) = 'requester'
  );
create policy "job inputs: parties read" on storage.objects
  for select to authenticated using (
    bucket_id = 'job-inputs' and public.job_role(public.job_id_of(name)) in ('requester', 'worker')
  );
create policy "job outputs: worker writes" on storage.objects
  for insert to authenticated with check (
    bucket_id = 'job-outputs' and public.job_role(public.job_id_of(name)) = 'worker'
  );
create policy "job outputs: parties read" on storage.objects
  for select to authenticated using (
    bucket_id = 'job-outputs' and public.job_role(public.job_id_of(name)) in ('requester', 'worker')
  );
