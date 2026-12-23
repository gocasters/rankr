# Leaderboard Scoring Service

### Table of Contents

1. [Overview](#1-overview)
2. [Core Architecture](#2-core-architecture)
3. [Usage](#3-usage)
    * [Run leaderboard-scoring app](#run-leaderboard-scoring-app)
    * [Stopping service](#stopping-service)
    * [Testing Guide](#testing-guide)
4. [API Endpoints](#4-api-endpoints)
5. [gRPC API](#5-grpc-api)
    * [Service Discovery](#service-discovery)
    * [Calling the GetLeaderboard Method](#calling-the-getleaderboard-method)

---

## 1. Overview

The **Leaderboard Scoring Service** is a resilient, event-driven microservice that calculates and maintains real-time
user leaderboards. It consumes contribution events, updates user scores, and exposes an API to query the rankings. The
architecture is designed for high performance, data integrity, and fault tolerance.

## 2. Core Architecture

The service is built on a clean, layered architecture (`delivery` -> `service` -> `repository`) and relies on several
key patterns:

* **Event-Driven Consumption**: The service uses [Watermill](https://watermill.io/) to subscribe to a message broker in
  a broker-agnostic way. It processes events from a `CONTRIBUTION_REGISTERED` topic.

* **Resilience and Data Integrity**: To ensure every event is processed exactly once from a business logic perspective,
  we combine two strategies:

    1. **At-Least-Once Delivery**: The consumer uses an `ACK/NACK` protocol with the broker, guaranteeing that no events
       are lost during transient failures.

    2. **Idempotent Consumer**: A robust idempotency check using a temporary lock and a processed-event list in Redis
       prevents duplicate messages from being processed more than once.

* **Disaster Recovery**: The service includes a snapshot mechanism to periodically save the state of the Redis
  leaderboards to PostgreSQL. A restore function can quickly rebuild the leaderboards from the latest snapshot after a
  failure, avoiding the need to reprocess the entire event history.

📘 **Related Documentation:**  
For detailed information about Redis key structures and snapshot policies, see  
➡️ [**Leaderboard Keys Documentation**](./doc/leaderboard_keys.md)

---

### Event-Driven Models: Push-Based vs Pull-Based (JetStream Native Batching)

Recently, while implementing **batch processing** in the `leaderboard-scoring` service, we explored two event-driven
communication patterns:

#### 🔹 Push-Based Model

Used for *real-time leaderboard updates* via **Watermill**:

- JetStream automatically pushes messages to the consumer.
- Each event is processed as soon as it arrives.
- ✅ Low latency, ideal for instant score updates.
- ⚠️ Higher DB load since every event triggers a separate write.

```

Webhook → JetStream → Watermill Consumer → Process → Update Redis

```

#### 🔹 Pull-Based Model (JetStream Native)

Used for *batch persistence* of processed events:

- The consumer **actively requests** messages (e.g., 500 at a time).
- Messages are processed and stored in PostgreSQL as a single batch.
- ✅ 10x faster persistence and 99% less DB load.
- ✅ Fully fault-tolerant (JetStream handles retries).
- ✅ No in-memory buffering, reliable by design.

```

Processed Events → JetStream ← Pull Consumer (Batch 500) → PostgreSQL

````

#### Why JetStream Native Batching?

- **Performance**: Batch inserts reduce I/O and transaction overhead.
- **Efficiency**: Lower connection usage and better throughput.
- **Reliability**: Automatic redelivery and checkpointing by JetStream.
- **Control**: Consumer defines batch size, wait interval, and backpressure.
- **Cost Reduction**: Fewer DB writes → lower operational cost.

In summary,

- **Push-based** → for **real-time scoring (low latency)**
- **Pull-based (native batching)** → for **efficient event persistence (high throughput)**

Together, they achieve both **speed and scalability** in production.

## 3. Usage

### Run leaderboard-scoring app

```bash
  # run compose file
 docker compose -f deploy/leaderboardscoring/development/docker-compose.no-service.yml up -d
  # run leaderboard-scoring app
 go run ./cmd/leaderboardscoring/main.go serve --migrate-up
 
  # for show containers log
 docker compose -f deploy/leaderboardscoring/development/docker-compose.no-service.yml logs -f
````

### Stopping service

```bash
  # stopping leaderboard-scoring service
 ctrl + c
 
  # for down containers
 docker compose -f deploy/leaderboardscoring/development/docker-compose.no-service.yml down -v
```

---

### Testing Guide

This guide covers two testing approaches: automated integration tests and manual end-to-end testing.

➡️ **[Leaderboard Scoring Testing Guide](./test/test_readme.md)**

---

## 4. API Endpoints

The service exposes a basic HTTP API for health checks.

| Method | Endpoint           | Description                       |
|:-------|:-------------------|:----------------------------------|
| `GET`  | `/v1/health-check` | Checks the health of the service. |

### Recent project scores (#239)

`GET /v1/projects/:id/recent-scores` accepts the Rankr project UUID. It
resolves the public GitHub repository through the project service before
reading scores. The response contains `repository_id` and up to ten events
with `event_type`, `score` and `timestamp`, newest first. Voided scores and
events from other repositories are excluded. Each row is a score award.
A source event that awards multiple scores can appear more than once.

The route requires both `project_api.base_url` and `public_score_repos`.
Only list verified project UUIDs and numeric GitHub repository IDs whose
score histories may be published. A project's own visibility setting alone
does not authorize publication. Remove the entry and restart before changing
visibility or ownership. The example uses a local fixture.

For a local demo with the project API from #399 running on port 8084, include
`/v1/projects/public/:id` in that service's `http_server.public_paths`.
Use a different HTTP port from leaderboardstat when running both locally.

```yaml
http_server:
  host: "127.0.0.1"
  port: 8087
  public_paths: ["/v1/projects/:id/recent-scores"]
project_api:
  base_url: "http://127.0.0.1:8084"
  timeout: 5s
  public_score_repos:
    "9a0a1c5c-38c2-4717-b250-54515830b35f": 5001
```

To run the query test, set `RANKR_TEST_POSTGRES` to a test PostgreSQL
connection URL and run `go test -run '^TestRecentScores$' ./leaderboardscoringapp/repository/database`
from the repository root. The test uses temporary tables.

## 5. gRPC API

The primary way to query leaderboard data is through the gRPC API. You can interact with this API using a tool like [
`grpcurl`](https://github.com/fullstorydev/grpcurl).

### Service Discovery

First, ensure the service is running. You can then list all available services and describe the leaderboard service to
see its methods. (Assuming the gRPC server is on port `8090`).

**List all services:**

```bash
grpcurl -plaintext localhost:8090 list
```

**Describe the leaderboard service:**

```bash
grpcurl -plaintext localhost:8090 describe leaderboardscoring.v1.LeaderboardScoringService
```

### Calling the GetLeaderboard Method

You can call the `GetLeaderboard` RPC to fetch data.

**Example 1: Get the global monthly leaderboard (first 10 users)**

* **For Linux/macOS:**

  ```bash
  grpcurl -plaintext -d '{ "timeframe": "TIMEFRAME_MONTHLY", "page_size": 10, "offset": 0 }' localhost:8090 leaderboardscoring.v1.LeaderboardScoringService.GetLeaderboard
  ```

* **For Windows (cmd.exe):**

  ```bash
  grpcurl -plaintext -d "{ \"timeframe\": \"TIMEFRAME_MONTHLY\", \"page_size\": 10, \"offset\": 0 }" localhost:8090 leaderboardscoring.v1.LeaderboardScoringService.GetLeaderboard
  ```

**Example 2: Get the weekly leaderboard for a specific project**

* **For Linux/macOS:**

  ```bash
  grpcurl -plaintext -d '{ "timeframe": "TIMEFRAME_WEEKLY", "project_id": "gocasters/rankr", "page_size": 10, "offset": 0 }' localhost:8090 leaderboardscoring.v1.LeaderboardScoringService.GetLeaderboard
  ```

* **For Windows (cmd.exe):**

  ```bash
  grpcurl -plaintext -d "{ \"timeframe\": \"TIMEFRAME_WEEKLY\", \"project_id\": \"gocasters/rankr\", \"page_size\": 10, \"offset\": 0 }" localhost:8090 leaderboardscoring.v1.LeaderboardScoringService.GetLeaderboard
  ```
