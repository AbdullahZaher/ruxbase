-- auth_checked

		BEGIN
			IF snapshot ->> 'mac' = (SELECT encode(public.hmac(convert_to(jsonb_build_array(snapshot -> 'token', snapshot -> 'auth', snapshot -> 'exp', pg_backend_pid(), extract(epoch FROM transaction_timestamp()), extract(epoch FROM statement_timestamp()), pg_current_snapshot()::text)::text, 'UTF8'), k.key, 'sha256'), 'hex') FROM ruxbase_rls.snapshot_key AS k) THEN
				IF current_setting('ruxbase.token', true) IS NOT DISTINCT FROM snapshot ->> 'token'
					AND (snapshot ->> 'auth' IS NULL OR extract(epoch FROM clock_timestamp()) < (snapshot ->> 'exp')::numeric)
				THEN
					RETURN nullif(snapshot -> 'auth', 'null'::jsonb);
				END IF;
			END IF;

			RETURN ruxbase_rls.auth();
		END
		
-- auth_snapshot

			SELECT s.claims || jsonb_build_object('mac', (SELECT encode(public.hmac(convert_to(jsonb_build_array(s.claims -> 'token', s.claims -> 'auth', s.claims -> 'exp', pg_backend_pid(), extract(epoch FROM transaction_timestamp()), extract(epoch FROM statement_timestamp()), pg_current_snapshot()::text)::text, 'UTF8'), k.key, 'sha256'), 'hex') FROM ruxbase_rls.snapshot_key AS k))
			FROM (
				SELECT jsonb_build_object(
					'token', a.token,
					'auth', a.auth,
					'exp', CASE WHEN a.auth IS NULL THEN NULL
						ELSE (convert_from(ruxbase_rls.base64url_decode(split_part(a.token, '.', 2)), 'UTF8')::jsonb ->> 'exp')::numeric END
				) AS claims
				FROM (SELECT current_setting('ruxbase.token', true) AS token, ruxbase_rls.auth() AS auth OFFSET 0) AS a
				OFFSET 0
			) AS s
		
-- rls_related_list

SELECT CASE __rls_auth.a ->> 'collectionId'
  WHEN '_pb_users_auth_' THEN EXISTS (SELECT DISTINCT (1) FROM "rls_related" LEFT JOIN "users" "rls_related-owner" ON "rls_related-owner"."id" = "rls_related"."owner" WHERE (("rls_related"."owner" = (__rls_auth.a ->> 'id') AND "rls_related-owner"."verified" = TRUE)) AND ("rls_related"."id" = $1))
  WHEN 'kpv709sk2lqbqk8' THEN EXISTS (SELECT DISTINCT (1) FROM "rls_related" LEFT JOIN "users" "rls_related-owner" ON "rls_related-owner"."id" = "rls_related"."owner" WHERE (("rls_related"."owner" = (__rls_auth.a ->> 'id') AND "rls_related-owner"."verified" = TRUE)) AND ("rls_related"."id" = $1))
  WHEN 'pbc_3142635823' THEN EXISTS (SELECT DISTINCT (1) FROM "rls_related" LEFT JOIN "users" "rls_related-owner" ON "rls_related-owner"."id" = "rls_related"."owner" WHERE (("rls_related"."owner" = (__rls_auth.a ->> 'id') AND "rls_related-owner"."verified" = TRUE)) AND ("rls_related"."id" = $1))
  WHEN 'v851q4r790rhknl' THEN EXISTS (SELECT DISTINCT (1) FROM "rls_related" LEFT JOIN "users" "rls_related-owner" ON "rls_related-owner"."id" = "rls_related"."owner" WHERE (("rls_related"."owner" = (__rls_auth.a ->> 'id') AND "rls_related-owner"."verified" = TRUE)) AND ("rls_related"."id" = $1))
  ELSE EXISTS (SELECT DISTINCT (1) FROM "rls_related" LEFT JOIN "users" "rls_related-owner" ON "rls_related-owner"."id" = "rls_related"."owner" WHERE (((("rls_related"."owner")::text = '' OR "rls_related"."owner" IS NULL) AND "rls_related-owner"."verified" = TRUE)) AND ("rls_related"."id" = $1)) END
FROM (SELECT ruxbase_rls.auth_checked($2) AS a OFFSET 0) AS __rls_auth

