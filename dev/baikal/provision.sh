#!/bin/sh
# Run by the Baikal image's entrypoint, before it fixes file ownership.
set -e
php /opt/stage/provision.php
