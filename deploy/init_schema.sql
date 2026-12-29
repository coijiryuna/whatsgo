-- Jalankan sebagai superuser PostgreSQL: sudo -u postgres psql
CREATE DATABASE wa_gateway;

CREATE USER wa_user WITH ENCRYPTED PASSWORD 'ganti_password_kuat';

\c wa_gateway

CREATE SCHEMA IF NOT EXISTS whatsapp_api AUTHORIZATION wa_user;

GRANT ALL PRIVILEGES ON SCHEMA whatsapp_api TO wa_user;
ALTER ROLE wa_user IN DATABASE wa_gateway SET search_path TO whatsapp_api, public;
