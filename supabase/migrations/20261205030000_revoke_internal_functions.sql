-- 내부에서만 쓰는 함수는 API 로 부를 수 없게 한다.
-- (get_env_card, get_env_bundle, get_bundle_files 는 카드 공유용으로 일부러 열어 둔다.)
revoke execute on function public.can_read_card(uuid) from public, anon, authenticated;
revoke execute on function public.jobs_after_assign() from public, anon, authenticated;
revoke execute on function public.jobs_guard() from public, anon, authenticated;
revoke execute on function public.touch_updated_at() from public, anon, authenticated;
revoke execute on function public.job_role(uuid) from public, anon;
grant execute on function public.job_role(uuid) to authenticated;
