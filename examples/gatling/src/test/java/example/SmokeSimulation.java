package example;

import static io.gatling.javaapi.core.CoreDsl.*;
import static io.gatling.javaapi.http.HttpDsl.*;

import io.gatling.javaapi.core.*;
import io.gatling.javaapi.http.*;

/**
 * A small example. BASE_URL is your Gateway; RUN_ID comes from pxlrun and goes on every request as
 * X-Run-Id, so the run shows up in your own traces and logs.
 */
public class SmokeSimulation extends Simulation {

  private static final String BASE_URL = System.getenv().getOrDefault("BASE_URL", "http://127.0.0.1:8787");
  private static final String RUN_ID = System.getenv().getOrDefault("RUN_ID", "not-registered");

  private final HttpProtocolBuilder httpProtocol =
      http.baseUrl(BASE_URL).header("X-Run-Id", RUN_ID);

  private final ScenarioBuilder scn =
      scenario("smoke").exec(http("health").get("/healthz").check(status().is(200)));

  {
    int seconds = Integer.parseInt(System.getenv().getOrDefault("DURATION", "30"));
    setUp(scn.injectOpen(constantUsersPerSec(20).during(seconds))).protocols(httpProtocol);
  }
}
