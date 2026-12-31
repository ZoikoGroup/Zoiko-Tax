-- The largest page the source watch keeps: 2.5 MB, up from 2 MB.
--
-- One official file on the watch list, the chapter of the Minnesota statutes on
-- sales tax, is larger than the old bound, so it could never be compared. The
-- application holds the same bound (sourcewatch.MaxBytes).

ALTER TABLE ztax.source_watch_page
  DROP CONSTRAINT source_watch_page_size,
  ADD CONSTRAINT source_watch_page_size CHECK (octet_length(body) BETWEEN 1 AND 2621440);
