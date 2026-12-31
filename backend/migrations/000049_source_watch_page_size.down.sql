-- Local development only. See 000004's header: production is forward-only.
-- NOT VALID: a page kept under the larger bound stays.
ALTER TABLE ztax.source_watch_page
  DROP CONSTRAINT IF EXISTS source_watch_page_size,
  ADD CONSTRAINT source_watch_page_size CHECK (octet_length(body) BETWEEN 1 AND 2097152) NOT VALID;
