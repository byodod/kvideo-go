# Security Policy

## Reporting a vulnerability

Please **do not** open a public issue for security problems. Instead, open a
private security advisory on GitHub (Repository → Security → Advisories) or
contact the maintainer directly.

## Deployment checklist

This project is a self-hosted aggregation front-end. A safe deployment:

1. **Never commit secrets.** All settings live in `.env` (git-ignored). The
   repository contains only `.env.example`.
2. **Keep access control on.** Set `ADMIN_PASSWORD` (and `PREMIUM_PASSWORD` if
   you use premium sources). With no password the instance is open to anyone
   who can reach it.
3. **Bind to localhost behind a reverse proxy.** `ADDR=127.0.0.1:3000` and let
   nginx/Caddy terminate TLS; keep `COOKIE_SECURE=true` on HTTPS deployments.
4. **Keep SSRF protection enabled.** `PROXY_ALLOW_PRIVATE` must stay `false`
   on public deployments — otherwise `/api/proxy` becomes an open relay into
   your private network. Use `PROXY_ALLOW_HOSTS` if you need a domain allow-list.
5. **Trust proxy headers only behind your own proxy.** `TRUST_PROXY=true`
   makes the app read `CF-Connecting-IP` / `X-Forwarded-For`; a directly
   exposed instance should set it to `false`.
6. **Rotate any credential that ever landed in a public repo.** History is
   forever: rewrite before pushing, and rotate after a leak.

## What the built-in protections cover

- Password / multi-account sessions with HMAC-signed, HttpOnly cookies.
- Per-IP rate limits (login, search, media proxy).
- SSRF guard: scheme allow-list, DNS resolution + private/loopback/link-local
  /CGNAT/ULA rejection, redirect re-validation, optional host allow-list.
- CSP without inline scripts, `nosniff`, `X-Frame-Options`, no-referrer.
- Optional container hardening: non-root, read-only rootfs, dropped caps,
  `no-new-privileges`; systemd sandboxing in `deploy/kvideo-go.service`.

## Supported versions

Only the latest `main` is supported with security fixes.
