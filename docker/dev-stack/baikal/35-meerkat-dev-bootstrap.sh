#!/bin/sh
# Skips Baikal's web install wizard for the dev stack (docker-compose.dev.yml):
# on first start it writes config/baikal.yaml, creates the SQLite database and
# adds one DAV user with a default address book. Runs from the image's
# /docker-entrypoint.d, after the db folder exists and before the chown.
#
# Throwaway dev credentials, never for a real server:
#   DAV user   BAIKAL_DEV_USER / BAIKAL_DEV_PASSWORD   (default testuser / testpass)
#   admin UI   admin / BAIKAL_DEV_ADMIN_PASSWORD        (default admin)
set -e
ME=$(basename "$0")
ROOT=/var/www/baikal
CFG=$ROOT/config/baikal.yaml
DB=$ROOT/Specific/db/db.sqlite

if [ -f "$CFG" ]; then
  echo "$ME: info: baikal.yaml exists, leaving the configuration alone"
  exit 0
fi

U=${BAIKAL_DEV_USER:-testuser}
P=${BAIKAL_DEV_PASSWORD:-testpass}
A=${BAIKAL_DEV_ADMIN_PASSWORD:-admin}
REALM=BaikalDAV
VERSION=$(sed -n 's/.*"BAIKAL_VERSION", *"\([^"]*\)".*/\1/p' $ROOT/Core/Distrib.php)
hash() { printf '%s' "$2" | "$1" | cut -d' ' -f1; }

rm -f "$DB"
sqlite3 "$DB" < $ROOT/Core/Resources/Db/SQLite/db.sql
sqlite3 "$DB" <<SQL
INSERT INTO users (username, digesta1) VALUES ('$U', '$(hash md5sum "$U:$REALM:$P")');
INSERT INTO principals (uri, email, displayname) VALUES ('principals/$U', '$U@example.com', '$U');
INSERT INTO addressbooks (principaluri, displayname, uri, description, synctoken)
  VALUES ('principals/$U', 'Default Address Book', 'default', '', 1);
INSERT INTO calendars (synctoken, components) VALUES (1, 'VEVENT,VTODO');
INSERT INTO calendarinstances (calendarid, principaluri, displayname, uri, access, timezone)
  VALUES (last_insert_rowid(), 'principals/$U', 'Default calendar', 'default', 1, 'Europe/Berlin');
SQL

cat > "$CFG" <<YAML
system:
  configured_version: '$VERSION'
  timezone: 'Europe/Berlin'
  card_enabled: true
  cal_enabled: true
  dav_auth_type: 'Basic'
  admin_passwordhash: '$(hash sha256sum "admin:$REALM:$A")'
  failed_access_message: 'user %u authentication failure for Baikal'
  auth_realm: '$REALM'
  base_uri: ''
  invite_from: ''
database:
  sqlite_file: '$DB'
  backend: 'sqlite'
  mysql_host: ''
  mysql_dbname: ''
  mysql_username: ''
  mysql_password: ''
  encryption_key: '$(hash md5sum "$(date +%s)$$")'
  pgsql_host: ''
  pgsql_dbname: ''
  pgsql_username: ''
  pgsql_password: ''
YAML
echo "$ME: info: Baikal $VERSION configured, DAV user '$U' with address book 'default'"
