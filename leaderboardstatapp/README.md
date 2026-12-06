### Run leaderboard-stat App

```bash
  # run compose file
 docker compose -f deploy/leaderboardstat/development/docker-compose.no-service.yml up
  # run leaderboard-stat app
 go run ./cmd/leaderboardstat/main.go serve --migrate-up


 go run cmd/tui/main.go
 
 # select service and enter flags
 --migrate-up
```

### Stopping Service

```bash
  # stopping leaderboard-stat service
 ctrl + c
 
  # for down containers
 docker compose -f deploy/leaderboardstat/development/docker-compose.no-service.yml down
```

### Run Endpoints
```bash
 # check service healthy
 curl -X GET http://localhost:6011/v1/health-check
 
 # get a contributor's statistics
 curl -X GET http://localhost:6011/v1/contributors/8/stats
```

```bash
 # discover available grpc services
 grpcurl -plaintext localhost:8090 list
 grpcurl -plaintext localhost:8090 list leaderboardstat.LeaderboardStatService

 # describe a method
 grpcurl -plaintext localhost:8090 describe leaderboardstat.LeaderboardStatService.GetContributorStats
```

```bash 
 # call a gRPC method
  grpcurl -plaintext \
  -d '{"contributor_id": 8}' \
  localhost:8090 leaderboardstat.LeaderboardStatService.GetContributorStats
```

### Run Docker Containers
```bash
  ./deploy/docker-compose-dev-leaderboardstat-local.bash up
  
  docker build -f deploy/leaderboardstat/development/Dockerfile -t rankr-leaderboardstat:development . 
  
  # down containers
  ./deploy/docker-compose-dev-leaderboardstat-local.bash down
```
### Scheduled jobs
Two crons keep the public leaderboard (every minute) and contributor stats (every 10 minutes) fresh.
Names, schedules, config keys and freshness: [docs/leaderboardstat-crons.md](../docs/leaderboardstat-crons.md).

### Public contributor profiles

Set `STAT_GITHUB_PSEUDONYM_KEY` to a stable random secret of at least 32 bytes
(`RANKR_GITHUB_PSEUDONYM_KEY` in the stage environment) to enable enrichment.
Deploy the contributor migration and BatchGetGitHubProfiles RPC first. The
existing public leaderboard then resolves each page in one batch by GitHub ID.
Rows for public profiles can include `github_username`, `display_name` and
`avatar_url`. Anonymous or unresolved rows retain scores and use a stable,
project-scoped alias with the GitHub ID omitted. The fallback also applies if
contributor RPC is unavailable. Rotating the secret changes the aliases.
