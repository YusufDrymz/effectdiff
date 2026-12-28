# python-fastapi

An order service: Python 3.13 with FastAPI, SQLAlchemy, psycopg 3, redis-py, requests and httpx, on PostgreSQL and Redis.
It calls a payment service at `PAYMENTS_URL` and sends an event over HTTPS. Both are answered by
stubs, so nothing leaves your machine. You need only Docker and git.

The comparison works on commits, so copy this directory into a repository of its own, commit,
change something and run `effectdiff run`.
