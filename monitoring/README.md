# TokenPower monitoring agent

This directory contains only the lightweight collectors that run on the
TokenPower business host. Prometheus, Grafana, Alertmanager, and Feishu
notification remain on the existing Mozia monitoring host.

The agent exposes collectors on the business host's private or VPN address.
Firewall rules must allow the Mozia monitoring host to reach these ports and
must deny public access.

Before starting the agent, create the `tokenpower_monitor` PostgreSQL role in
both databases with [postgres/init-monitor-user.sql](postgres/init-monitor-user.sql).
Store the rendered environment file outside Git with mode `0600`.

Example commands on the business host are shown below. They are intentionally
not executed by repository changes.

```sh
cp monitoring/.env.agent.example /opt/mozia/secrets/tokenpower-monitoring-agent.env
chmod 600 /opt/mozia/secrets/tokenpower-monitoring-agent.env
docker compose --env-file /opt/mozia/secrets/tokenpower-monitoring-agent.env \
  -f monitoring/docker-compose.agent.yml up -d
```

The application metrics listener is configured separately with
`TOKENPOWER_METRICS_BIND=0.0.0.0:9091`,
`TOKENPOWER_METRICS_HOST_IP=<business-host-private-ip>`, and
`TOKENPOWER_METRICS_TOKEN=<random-secret>` in the protected TokenPower runtime
environment. The host mapping keeps the listener on the private/VPN address.
