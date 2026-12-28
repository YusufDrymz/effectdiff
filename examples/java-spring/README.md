# java-spring

An order service: Java 21 with Spring Boot, JDBC with HikariCP, Lettuce, RestTemplate and `java.net.http`, on PostgreSQL and Redis.
It calls a payment service at `PAYMENTS_URL` and sends an event over HTTPS. Both are answered by
stubs, so nothing leaves your machine. You need only Docker and git.

The comparison works on commits, so copy this directory into a repository of its own, commit,
change something and run `effectdiff run`.

The first run downloads the Maven dependencies, which takes a few minutes.
