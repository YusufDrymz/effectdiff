package test.example;

import java.net.URI;
import javax.sql.DataSource;
import org.springframework.boot.SpringApplication;
import org.springframework.boot.autoconfigure.SpringBootApplication;
import org.springframework.boot.jdbc.DataSourceBuilder;
import org.springframework.context.annotation.Bean;

/** A small order service: Spring Boot, JDBC with HikariCP, Lettuce, RestTemplate and java.net.http. */
@SpringBootApplication
public class Application {
    public static void main(String[] args) {
        SpringApplication.run(Application.class, args);
    }

    // JDBC wants the user and the password apart from the address.
    @Bean
    DataSource dataSource() {
        URI url = URI.create(System.getenv("DATABASE_URL"));
        String[] user = url.getUserInfo().split(":", 2);
        String query = url.getQuery() == null ? "" : "?" + url.getQuery();
        return DataSourceBuilder.create()
                .url("jdbc:postgresql://" + url.getHost() + ":" + url.getPort() + url.getPath() + query)
                .username(user[0])
                .password(user[1])
                .build();
    }
}
