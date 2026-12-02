-- The shop app's two databases, each with its own user. The passwords are
-- the ones `./sandbox.sh demo` puts in kith; `./sandbox.sh db-password`
-- changes them here.
CREATE ROLE app_dev LOGIN PASSWORD 'dev-db-1';
CREATE DATABASE app_dev OWNER app_dev;
REVOKE CONNECT ON DATABASE app_dev FROM PUBLIC;

CREATE ROLE app_prod LOGIN PASSWORD 'prod-db-1';
CREATE DATABASE app_prod OWNER app_prod;
REVOKE CONNECT ON DATABASE app_prod FROM PUBLIC;
