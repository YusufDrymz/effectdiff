# php-pdo

An order service: PHP 8.4 with PDO, phpredis and the curl extension, on MySQL and Redis.
It calls a payment service at `PAYMENTS_URL` and sends an event over HTTPS. Both are answered by
stubs, so nothing leaves your machine. You need only Docker and git.

The comparison works on commits, so copy this directory into a repository of its own, commit,
change something and run `effectdiff run`.
