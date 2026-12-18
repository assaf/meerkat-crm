<?php
// Replaces Baikal's web installer: writes the config and creates one user with
// an address book and a calendar. Does nothing if the database already exists.

$root = '/var/www/baikal';
$dbFile = "$root/Specific/db/db.sqlite";
$user = getenv('BAIKAL_USER');
$password = getenv('BAIKAL_PASSWORD');
$realm = 'BaikalDAV';

if (file_exists($dbFile)) {
    exit(0);
}

$version = '0.10.1'; // keep in step with the image tag in dev/compose.yml
$adminHash = hash('sha256', "admin:$realm:$password");

file_put_contents("$root/config/baikal.yaml", <<<YAML
system:
    configured_version: '$version'
    timezone: UTC
    card_enabled: true
    cal_enabled: true
    invite_from: ''
    dav_auth_type: Basic
    admin_passwordhash: $adminHash
    failed_access_message: 'user %u authentication failure for Baikal'
    auth_realm: $realm
    base_uri: ''
database:
    backend: sqlite
    sqlite_file: $dbFile
    encryption_key: dev-stage-only
YAML);

@mkdir(dirname($dbFile), 0770, true);
$db = new PDO("sqlite:$dbFile.tmp");
$db->setAttribute(PDO::ATTR_ERRMODE, PDO::ERRMODE_EXCEPTION);
$db->exec(file_get_contents("$root/Core/Resources/Db/SQLite/db.sql"));

$run = function (string $sql, array $args) use ($db) {
    $db->prepare($sql)->execute($args);
};
$principal = "principals/$user";
$run('INSERT INTO users (username, digesta1) VALUES (?, ?)', [$user, md5("$user:$realm:$password")]);
$run('INSERT INTO principals (uri, email, displayname) VALUES (?, ?, ?)', [$principal, "$user@stage.test", $user]);
$run('INSERT INTO addressbooks (principaluri, displayname, uri, description) VALUES (?, ?, ?, ?)',
    [$principal, 'Stage contacts', 'default', '']);
$run('INSERT INTO calendars (components) VALUES (?)', ['VEVENT,VTODO']);
$run('INSERT INTO calendarinstances (calendarid, principaluri, access, displayname, uri) VALUES (?, ?, 1, ?, ?)',
    [$db->lastInsertId(), $principal, 'Stage calendar', 'default']);

// Renamed last, so an interrupted run starts over.
rename("$dbFile.tmp", $dbFile);
touch("$root/Specific/INSTALL_DISABLED");
