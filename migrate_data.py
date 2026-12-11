#!/usr/bin/env python3
"""Migrate a Meerkat SQLite database into the Postgres schema.

Reads the source SQLite file, copies every shared column into the target
Postgres tables in foreign-key dependency order, and resets identity
sequences afterwards. Columns that exist only in Postgres keep their
migration defaults; fts_vec columns are filled by the FTS triggers.
"""
import os
import sqlite3
import sys

import psycopg

SRC = os.path.expanduser("~/Projects/meerkat/data/meerkat.db")
DSN = sys.argv[1]


def main():
    src = sqlite3.connect(SRC)
    src.row_factory = sqlite3.Row
    with psycopg.connect(DSN, autocommit=False) as dst:
        dst.execute("SET timezone = 'UTC'")
        # Target schema: table -> {column: data_type}
        target = {}
        for table, col, dtype in dst.execute(
            "SELECT table_name, column_name, data_type FROM information_schema.columns "
            "WHERE table_schema = 'public'"
        ):
            target.setdefault(table, {})[col] = dtype
        # FK dependency graph within public schema
        deps = {t: set() for t in target}
        for table, ref in dst.execute(
            "SELECT tc.table_name, ccu.table_name FROM information_schema.table_constraints tc "
            "JOIN information_schema.constraint_column_usage ccu "
            "ON tc.constraint_name = ccu.constraint_name AND tc.table_schema = ccu.table_schema "
            "WHERE tc.constraint_type = 'FOREIGN KEY' AND tc.table_schema = 'public'"
        ):
            if ref in deps and ref != table:
                deps[table].add(ref)
        order, done = [], set()
        remaining = set(target)
        while remaining:
            ready = sorted(t for t in remaining if not (deps.get(t, set()) - done))
            if not ready:  # cycle: fall back to alphabetical
                ready = [sorted(remaining)[0]]
            for t in ready:
                order.append(t)
                done.add(t)
                remaining.discard(t)

        src_tables = {r[0] for r in src.execute(
            "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'")}

        def convert(value, dtype):
            if value is None:
                return None
            if dtype == "boolean":
                if isinstance(value, bool):
                    return value
                if isinstance(value, (int, float)):
                    return value != 0
                return str(value).lower() in ("1", "true", "t", "yes")
            if isinstance(value, bytes):
                return value
            return value if isinstance(value, str) else str(value)

        total = 0
        for table in order:
            if table not in src_tables or table in ("schema_migrations", "encryption_key_check"):
                continue
            src_cols = [r[1] for r in src.execute(f"PRAGMA table_info({table})")]
            cols = [c for c in src_cols if c in target.get(table, {}) and c != "fts_vec"]
            if not cols:
                continue
            rows = src.execute(f"SELECT {', '.join(cols)} FROM {table}").fetchall()
            if not rows:
                print(f"{table}: 0 rows")
                continue
            types = target[table]
            data = [tuple(convert(v, types[c]) for v, c in zip(row, cols)) for row in rows]
            placeholders = ", ".join(["%s"] * len(cols))
            sql = f"INSERT INTO {table} ({', '.join(cols)}) VALUES ({placeholders})"
            with dst.cursor() as cur:
                cur.executemany(sql, data)
            total += len(data)
            print(f"{table}: {len(data)} rows")
        dst.commit()

        # Reset identity sequences past the imported ids.
        with dst.cursor() as cur:
            for table, col in dst.execute(
                "SELECT table_name, column_name FROM information_schema.columns "
                "WHERE table_schema = 'public' AND is_identity = 'YES'"
            ):
                ident = '"' + table + '"'
                cur.execute(
                    "SELECT setval(pg_get_serial_sequence(%s, %s), "
                    "COALESCE((SELECT MAX(" + col + ") FROM " + ident + "), 1))",
                    (ident, col),
                )
        dst.commit()
        print(f"total copied: {total}")


if __name__ == "__main__":
    main()
