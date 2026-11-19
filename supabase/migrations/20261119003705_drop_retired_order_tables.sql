-- Product listings, orders, hosted execution and file delivery were retired (harness sharing only).
-- All tables were empty when dropped. No CASCADE: fail if anything still depends on them.
DROP TABLE IF EXISTS public.deliveries;
DROP TABLE IF EXISTS public.files;
DROP TABLE IF EXISTS public.order_events;
DROP TABLE IF EXISTS public.runs;
DROP TABLE IF EXISTS public.orders;
DROP TABLE IF EXISTS public.products;
DROP TABLE IF EXISTS public.agents;
DROP TABLE IF EXISTS public.credentials;
