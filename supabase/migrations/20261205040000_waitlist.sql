-- 랜딩 페이지 대기 명단. 누구나 넣을 수만 있고 읽을 수는 없다 (관리자는 대시보드에서 본다).
create table public.waitlist (
  id bigint generated always as identity primary key,
  email text not null check (char_length(email) <= 254 and email ~* '^[^\s@]+@[^\s@]+\.[^\s@]+$'),
  role text not null default 'both' check (role in ('both', 'worker', 'client')),
  created_at timestamptz not null default now()
);

create unique index waitlist_email_idx on public.waitlist (lower(email));

alter table public.waitlist enable row level security;

create policy "anyone can join the waitlist" on public.waitlist
  for insert to anon, authenticated with check (true);

revoke select, update, delete on public.waitlist from anon, authenticated;
grant insert (email, role) on public.waitlist to anon, authenticated;
