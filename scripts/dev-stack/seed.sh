#!/usr/bin/env bash
# Seeds the dev stage (docker-compose.dev.yml) so every integration is ready to use:
#
#   Meerkat   user demo / test_12345 with demo contacts, notes, activities and reminders,
#             a calendar subscription to the fixture .ics feed, and, when Baikal runs,
#             a two-way CardDAV connection to it, synced once
#   Radicale  address book /testuser/contacts/
#   Immich    admin admin@example.com / testpass and an API key, written to .dev-stack.env
#
# Idempotent: an existing demo user, address book or Immich admin is left alone.
# Services whose profile is not running are skipped. Needs curl and jq.
#
#   MEERKAT_URL=http://localhost:8080 scripts/dev-stack/seed.sh   # seed a `go run` backend instead
set -euo pipefail
cd "$(dirname "$0")/../.."

MEERKAT_URL=${MEERKAT_URL:-http://localhost:7400}
BAIKAL_URL=${BAIKAL_URL:-http://localhost:7401}
RADICALE_URL=${RADICALE_URL:-http://localhost:7402}
IMMICH_URL=${IMMICH_URL:-http://localhost:7404}
OUT=.dev-stack.env

for t in curl jq; do command -v $t >/dev/null || { echo "seed.sh needs $t" >&2; exit 1; }; done
up() { curl -s -o /dev/null --max-time 3 "$1"; }
say() { printf '  %-9s %s\n' "$1" "$2"; }

# --- Meerkat -----------------------------------------------------------------
J=$(mktemp); trap 'rm -f "$J"' EXIT
api() { curl -sf -b "$J" -c "$J" -H 'Content-Type: application/json' -X "$1" "$MEERKAT_URL/api/v1$2" ${3:+-d "$3"}; }
login() { api POST /login '{"identifier":"demo","password":"test_12345"}' >/dev/null; }

up "$MEERKAT_URL/health" || { echo "Meerkat is not reachable at $MEERKAT_URL" >&2; exit 1; }
if login 2>/dev/null; then
  say Meerkat "user demo exists, data left as is"
else
  api POST /register '{"username":"demo","email":"demo@example.com","password":"test_12345"}' >/dev/null
  login
  soon=$(date -d '+5 days' +%m-%d 2>/dev/null || date -v+5d +%m-%d)
  d() { date -u -d "$1" +%Y-%m-%dT10:00:00Z 2>/dev/null || date -u -v"${1%% days}d" +%Y-%m-%dT10:00:00Z; }  # GNU, then BSD/macOS date
  c() { api POST /contacts "$1" | jq -r '.ID // .id // .contact.ID'; }
  anna=$(c '{"firstname":"Anna","lastname":"Schmidt","nickname":"Anni","gender":"female","email":"anna@example.com","phone":"+49 151 2345678","birthday":"1988-'"$soon"'","circles":["Friends"],"food_preference":"Vegetarian, loves Thai food","how_we_met":"University in Munich"}')
  ben=$(c '{"firstname":"Ben","lastname":"Schmidt","gender":"male","birthday":"1986-03-14","circles":["Friends"],"work_information":"Architect"}')
  carla=$(c '{"firstname":"Carla","lastname":"Rossi","gender":"female","email":"carla.rossi@example.com","birthday":"1992-07-02","circles":["Work"],"work_information":"Product manager at Acme"}')
  david=$(c '{"firstname":"David","lastname":"Chen","gender":"male","phone":"+1 415 555 0101","birthday":"1979-11-30","circles":["Work","Mentors"],"how_we_met":"Conference in Berlin 2019"}')
  emma=$(c '{"firstname":"Emma","lastname":"Weber","gender":"female","birthday":"1958-05-21","circles":["Family"],"address":"Hauptstr. 1, 80331 Munich"}')
  felix=$(c '{"firstname":"Felix","lastname":"Weber","gender":"male","birthday":"2015-09-08","circles":["Family"]}')
  gina=$(c '{"firstname":"Gina","lastname":"Okafor","gender":"female","email":"gina@example.com","circles":["Neighbours"],"food_preference":"Allergic to nuts"}')
  hugo=$(c '{"firstname":"Hugo","lastname":"Martin","gender":"male","birthday":"1990-01-17","circles":["Sports","Friends"],"note":"Tuesday running group"}')
  rel() { api POST "/contacts/$1/relationships" "$2" >/dev/null; }
  rel "$anna" '{"name":"Ben Schmidt","type":"Spouse","related_contact_id":'"$ben"'}'
  rel "$anna" '{"name":"Mia","type":"Child","gender":"female","birthday":"2019-04-12"}'
  rel "$emma" '{"name":"Felix Weber","type":"Grandchild","related_contact_id":'"$felix"'}'
  rel "$carla" '{"name":"David Chen","type":"Colleague","related_contact_id":'"$david"'}'
  n() { api POST "/contacts/$1/notes" '{"content":"'"$2"'","date":"'"$(d "$3")"'"}' >/dev/null; }
  n "$anna" "Starting a new job at the city planning office in January." "-10 days"
  n "$anna" "Mia starts school next autumn." "-40 days"
  n "$david" "Recommended the book Thinking in Systems." "-20 days"
  n "$gina" "Lent us her ladder, return it!" "-3 days"
  api POST /notes '{"content":"Journal: great weekend hiking in the Alps.","date":"'"$(d '-6 days')"'"}' >/dev/null
  a() { api POST /activities '{"title":"'"$1"'","location":"'"$2"'","date":"'"$(d "$3")"'","contact_ids":['"$4"']}' >/dev/null; }
  a "Dinner at Thai Orchid" "Munich" "-14 days" "$anna,$ben"
  a "Coffee catch-up" "Cafe Luitpold" "-30 days" "$david"
  a "Project kickoff" "Acme office" "-7 days" "$carla,$david"
  a "Sunday lunch" "Home" "-2 days" "$emma,$felix"
  a "10k run" "Englischer Garten" "-1 days" "$hugo"
  r() { api POST "/contacts/$1/reminders" '{"message":"'"$2"'","remind_at":"'"$(d "$3")"'","recurrence":"'"$4"'","contact_id":'"$1"'}' >/dev/null; }
  r "$david" "Check in with David" "+3 days" "quarterly"
  r "$emma" "Call Mum" "+1 days" "weekly"
  r "$gina" "Return the ladder" "-1 days" "once"
  say Meerkat "user demo / test_12345 with 8 contacts, notes, activities, reminders"

  # Only meaningful inside the compose network, where `fixtures` resolves
  if [ "$MEERKAT_URL" = http://localhost:7400 ]; then
    cal=$(api POST /calendars '{"name":"Fixture calendar","url":"http://fixtures/calendar.ics","past_days":3650,"future_days":365}' |
      jq -r '.id // .calendar.id')
    created=$(api POST "/calendars/$cal/sync" | jq -r '.created // 0')
    say Meerkat "calendar subscription to http://fixtures/calendar.ics, $created event(s) imported"
  fi
fi

# --- Radicale ----------------------------------------------------------------
if up "$RADICALE_URL"; then
  code=$(curl -s -o /dev/null -w '%{http_code}' -u testuser:testpass -X MKCOL "$RADICALE_URL/testuser/contacts/" \
    -H 'Content-Type: application/xml' --data '<?xml version="1.0"?>
<mkcol xmlns="DAV:" xmlns:C="urn:ietf:params:xml:ns:carddav"><set><prop>
<resourcetype><collection/><C:addressbook/></resourcetype><displayname>Contacts</displayname>
</prop></set></mkcol>')
  case $code in
    201) say Radicale "address book /testuser/contacts/ created" ;;
    405|409) say Radicale "address book /testuser/contacts/ exists" ;;
    *) say Radicale "MKCOL returned HTTP $code" ;;
  esac
fi

# --- Meerkat -> Baikal CardDAV connection ------------------------------------
if up "$BAIKAL_URL" && [ "$MEERKAT_URL" = http://localhost:7400 ]; then
  if [ "$(api GET /carddav/connection | jq -r '.base_url // .connection.base_url // empty' 2>/dev/null)" != "" ]; then
    say Meerkat "CardDAV connection exists, left as is"
  else
    api PUT /carddav/connection '{"base_url":"http://baikal/dav.php","address_book_path":"/dav.php/addressbooks/testuser/default/","address_book_name":"Default Address Book","username":"testuser","password":"testpass","direction":"two_way","sync_enabled":true}' >/dev/null
    if api POST /carddav/connection/sync >/dev/null; then
      say Meerkat "CardDAV connection to Baikal (two-way), first sync done"
    else
      say Meerkat "CardDAV connection to Baikal saved, first sync FAILED: see Settings"
    fi
  fi
fi

# --- Immich ------------------------------------------------------------------
if up "$IMMICH_URL/api/server/ping"; then
  ij() { curl -sf -H 'Content-Type: application/json' "$@"; }
  ij -X POST "$IMMICH_URL/api/auth/admin-sign-up" -d '{"email":"admin@example.com","password":"testpass","name":"Admin"}' >/dev/null 2>&1 &&
    say Immich "admin admin@example.com / testpass created" || say Immich "admin exists"
  token=$(ij -X POST "$IMMICH_URL/api/auth/login" -d '{"email":"admin@example.com","password":"testpass"}' | jq -r .accessToken)
  if grep -q '^IMMICH_API_KEY=' "$OUT" 2>/dev/null &&
     curl -sf -o /dev/null -H "x-api-key: $(sed -n 's/^IMMICH_API_KEY=//p' "$OUT")" "$IMMICH_URL/api/users/me"; then
    say Immich "API key in $OUT still valid"
  else
    key=$(ij -X POST "$IMMICH_URL/api/api-keys" -H "Authorization: Bearer $token" \
      -d '{"name":"meerkat-dev","permissions":["all"]}' | jq -r .secret)
    { grep -v '^IMMICH_' "$OUT" 2>/dev/null || true
      echo "IMMICH_URL_HOST=$IMMICH_URL"
      echo "IMMICH_URL_INTERNAL=http://immich-server:2283"
      echo "IMMICH_API_KEY=$key"; } > "$OUT.tmp" && mv "$OUT.tmp" "$OUT"
    say Immich "API key written to $OUT"
  fi
fi
