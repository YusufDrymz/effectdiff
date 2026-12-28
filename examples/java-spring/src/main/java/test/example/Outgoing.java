package test.example;

import java.io.IOException;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.util.Map;
import org.springframework.stereotype.Component;
import org.springframework.web.client.RestTemplate;

/** The calls to other services. */
@Component
class Outgoing {
    private final RestTemplate payments = new RestTemplate();
    private final HttpClient events = HttpClient.newHttpClient();

    String charge(int order, int amount) {
        Map<?, ?> answer = payments.postForObject(
                System.getenv("PAYMENTS_URL") + "/charges", Map.of("order", order, "amount", amount), Map.class);
        return (String) answer.get("status");
    }

    void created(int order) throws IOException, InterruptedException {
        HttpRequest request = HttpRequest.newBuilder(URI.create(System.getenv("EVENTS_URL") + "/events"))
                .header("Content-Type", "application/json")
                .POST(HttpRequest.BodyPublishers.ofString("{\"order\":" + order + ",\"event\":\"created\"}"))
                .build();
        int status = events.send(request, HttpResponse.BodyHandlers.discarding()).statusCode();
        if (status >= 300) {
            throw new IOException("events: " + status);
        }
    }
}
