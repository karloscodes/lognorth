# Apps, agents, sensors, and robots

**Date:** 2026-11-27
**Status:** Draft
**Goal:** LogNorth watches sensors and robots of every common kind, next to
the apps and agents it watches. The server stays one container and one SQLite
file.

## Two interfaces

The people differ, so the interfaces differ (user, 27 November 2026). A team
that watches sensors does not watch web endpoints in the same place.

- **LogNorth: apps and agents.** Web backends, jobs, and agents. Endpoints,
  conversations, and tools are one kind of thing to the same people.
- **The devices interface: sensors and robots.** Fleets, devices, readings,
  and components.

Both share one engine: the four questions below, the detectors, the alert
delivery, quiet hours, channels, MCP, and the install. A team with both runs
two installs, and an agent reads both over MCP.

Open: is the devices interface a mode of the same image, chosen at setup, or
its own image built from the same repo? Decide before unit 4.

## One model: four questions

Every app answers the same four questions. An app answers only the questions
it sends data for. The data decides, so there is no "type" setting.

| Question | Signal | Web backend | Agent | Sensor | Robot |
|---|---|---|---|---|---|
| Is it there? | life: a ping or a check-in | LogNorth pings it every minute | it checks in when it runs | quiet against its own gaps | quiet, and each node present |
| Is it breaking? | errors, grouped into issues | exceptions, 5xx | tool errors, max turns reached | failed reads, against their normal rate | `/rosout` ERROR and FATAL |
| Does its work go well? | operations | endpoints: failure rate, p95 | conversations and tool calls: failed runs, loops, turns, duration | none | ROS actions: aborted goals, duration |
| Is its state normal? | readings and components | host readings, if it sends them | tokens and cost per run | readings: normal, stuck, limit | readings, components, topic rates |

Sensors are the only class with no work. A robot has work: a ROS 2 action is
an endpoint with a goal, an outcome, and a duration. `navigate_to_pose`
aborted 30% of its goals today, normally 2%.

### Work: one operation, five kinds

An operation is a named kind of work with an outcome and a duration. Its kind
comes from one table, set on ingest. A new kind of work is one new row in the
table, not a new branch in each detector and page.

| Kind | LogNorth sees it when | The name | It failed when | The UI says |
|---|---|---|---|---|
| `http` | the event has a route or a path | the route | status 500 or more, or an error | endpoints, requests |
| `conversation` | a root span with `gen_ai.*` attributes, or `context.conversation` | the agent, with `context.task` when sent | an error in it, or `context.outcome` is `failed` or `max_turns` | conversations |
| `tool` | a span with `gen_ai.tool.name` | the tool | the span has an error status | tools, calls |
| `job` | the event has `context.job` | the job | an error | jobs, runs |
| `action` | a goal ends on `<action>/_action/status` | the action | ABORTED | actions, goals |

`endpoint_stats` and `endpoint_durations` get a `kind` column. The detectors
(spike, drift, small endpoints, silence) read counts, failures, and durations,
so they cover every kind with no change.

A conversation is work with steps, the same as a web request with its
database calls. The run is `gen_ai.conversation.id` when the agent sends it,
else the trace id. The existing correlation "same request" (issue A fails
first in the same trace) becomes "same conversation" with no new code.
LogNorth does not judge whether an answer is good: that is evals, and evals
stay out.

### Screens and emails

- **The tabs follow the data:** `issues`, `logs`, then one work tab named by
  its kind (`endpoints`, `conversations`, `actions`, `jobs`), then `devices`.
  An app with more than one kind of work shows one `work` tab, grouped by
  kind.
- **The home page shows one line per app**, with the worst answer first, in
  the words of its kind.
- **Every alert has the same shape**, `<app> — <answer>`:

```
shop — /checkout failing: 12% of requests (normally 0.4%)
invoice-bot — 9 of 12 conversations failed since 10:00 (normally 1)
greenhouse — sensor-3 quiet for 40 min (normally reports every 5)
rover-fleet — rover-07: navigate_to_pose aborted 6 of 20 goals, lidar stale
```

### Translation

An endpoint is a named thing with its own normal. A log line is one thing that
happened, that a person would read.

| Web app | Agent | Robot | Sensor |
|---|---|---|---|
| endpoint (`POST /checkout`) | the agent's task (`refund-bot`), and each tool (`lookup_order`) | an action (`navigate_to_pose`), and each node | a series (`greenhouse-1 temperature`) |
| request | conversation | goal | report |
| log line | step: one model call or one tool call | a `/rosout` line, the end of a goal | a series starts or stops failing |
| status code | outcome: completed, failed, max_turns, handed_off | SUCCEEDED, CANCELED, ABORTED | a read: good or failed |
| duration | run time, turns, tokens | time to the end of the goal | the gap between reports |
| trace id | `gen_ai.conversation.id` | goal id | none |
| user | the person in the conversation | none | none |
| release | model and prompt version | the robot's software version | firmware version |
| ping | a check-in when it runs | the node list | quiet |
| SQL and HTTP calls inside a request | tool calls | service calls | none |

- **`handed_off` is an outcome, not a failure.** It counts, and its rate has
  a normal like any other.
- **A new prompt is a deploy.** The agent sends `release` with its model and
  prompt version, so the release marks show which prompt made conversations
  fail.
- **A goal's log lines.** While exactly one goal runs on an action server,
  the bridge gives that node's `/rosout` lines the goal id as their trace id.
  With two goals at once, it gives none, because the link would be weak.

One rule decides where data goes:

- A person would read it: an **event**.
- A chart would show it: a **reading**.
- It has a level: a **component**.

So a sensor report never becomes an event. 2,000 series at one report every
5 seconds would be 34M events a day, and nobody reads them.

## Two rules

1. **The server speaks two formats: LogNorth JSON and OTLP.** Every other
   protocol (MQTT, ROS, MAVLink, Home Assistant, serial) is the job of
   `lognorth-device`, on or near the device. The server can't do that job,
   because it runs on a VPS: the ROS graph, journald, `/proc`, MAVLink UDP, a
   LAN broker, and Home Assistant are on the device or behind its NAT. The
   offline buffer must be on the device too: the server can't keep data it
   never got. A Home Assistant token in the server would also be a bad
   trade: it has full access, so a LogNorth leak would open the locks and
   the alarm of a home.
2. **Data goes one way.** A device sends to LogNorth. LogNorth never sends a
   command to a device, and `lognorth-device` accepts no connection from the
   server.

## Device classes

| Class | Examples | Connects through | LogNorth gets |
|---|---|---|---|
| Microcontroller on Wi-Fi | ESP32, Pico W | HTTPS to the server, or MQTT, or `lognorth-device` on the LAN | readings, check-ins, a few error events |
| Sleepy battery sensor | Zigbee, BLE, LoRaWAN sensors, ESP32 in deep sleep | its hub: Zigbee2MQTT, Home Assistant, The Things Stack, ChirpStack | readings, battery, the hub's view of online and offline |
| Linux board or gateway | Raspberry Pi, Jetson, an OpenWrt router, a NAS | `lognorth-device` | host readings, journald, and every device behind it |
| ROS 2 robot | TurtleBot, warehouse AMRs, arms | `lognorth_ros` → `lognorth-device` | `/rosout` errors, `/diagnostics`, nodes, topic rates, battery |
| MAVLink vehicle | PX4 and ArduPilot drones, rovers, boats | `lognorth-device` on the companion computer | `STATUSTEXT` events, `SYS_STATUS` health and battery, heartbeat |
| Robot without ROS | a custom stack, a vendor SDK | an OTel SDK or JSON → `lognorth-device` | what it logs and measures |
| Hub | Home Assistant | `lognorth-device` reads its REST API | every entity, its unavailable state, its battery, and the hub's own health |
| Industrial | PLCs over Modbus, OPC UA | not supported. Telegraf has inputs for both and sends OTLP | readings, if the owner sets up Telegraf |
| Camera | any | not supported | |

Home Assistant gives the most reach for the least code. It already speaks
ESPHome, Zigbee (ZHA), Z-Wave, Matter, and BLE. One HA source covers all of
them. LogNorth also watches HA from the outside, so it can tell you when HA
itself goes down. An automation inside HA can't do that.

## The building blocks

| Block | What it is | Examples |
|---|---|---|
| Event | A log line: a message and a context. It exists today | a ROS log line, a journald error |
| Operation | A named kind of work with an outcome and a duration (see "Work") | `/checkout`, a conversation, `navigate_to_pose` |
| Device | One thing that sends data. It belongs to an app | `rover-07`, `0x00158d0001a2b3c4` |
| Reading | A named number from a device at a time | `temperature`, `battery`, `hz:/scan` |
| Component | A named part of a device with a level: ok, warn, error, stale | `lidar`, `gps`, `node:/nav2` |
| Status | `goodbye`: the device stops on purpose. `offline`: a hub saw it go | a robot docks, a Zigbee sensor drops off |

An app is a fleet, a site, or a home. One app key serves every device in it.
Any data from a device is a check-in. A reading with no values is a check-in
and nothing else.

A device has a stable id and an optional label. Zigbee2MQTT lets a user rename
a device. If the name were the key, a rename would lose the device's history.
So the key is the IEEE address, and the name is only the label.

## How devices differ, and what the detectors do about it

| Difference | Range | Rule |
|---|---|---|
| Cadence | 10 Hz on a robot to once an hour on a Zigbee sensor | Every detector learns the device's own cadence. No detector has a fixed time |
| Report style | On an interval, or on change only | "Stuck" needs readings in 10 of 12 buckets. A device that reports only on change is never stuck. It goes quiet |
| Power | Always on, roaming, sleepy | "Quiet" uses the device's own gaps. A sleepy device that wakes every 15 minutes is normal at 15 minutes |
| Clock | NTP, a hub's clock, no clock | `at` is optional. Without it, LogNorth uses the receive time. A future time becomes the receive time |
| Units | °C, °F, %, Hz | Each series stores a unit for display. The detectors ignore it |

## Data model

```sql
CREATE TABLE devices (
    id INTEGER PRIMARY KEY,
    api_key_id INTEGER NOT NULL,          -- the app
    key TEXT NOT NULL,                    -- stable: "rover-07", "0x00158d0001a2b3c4"
    label TEXT,                           -- "greenhouse temp"
    via TEXT,                             -- "zigbee2mqtt", "ros", "homeassistant", "http"
    first_seen DATETIME NOT NULL,
    last_seen DATETIME NOT NULL,
    status TEXT,                          -- NULL, "goodbye", "offline"; any data clears it
    status_at DATETIME,
    quiet_notified BOOLEAN DEFAULT 0,
    UNIQUE (api_key_id, key)
);

CREATE TABLE series (
    id INTEGER PRIMARY KEY,
    device_id INTEGER NOT NULL,
    name TEXT NOT NULL,                   -- "temperature", "hz:/scan"
    unit TEXT,
    last_value REAL,
    last_at DATETIME,
    limit_below REAL,                     -- the one setting, optional
    limit_above REAL,
    UNIQUE (device_id, name)
);

-- Kept 8 days: the detectors and the time-of-day baseline.
-- Bucket first, so one processor run writes one run of pages (see Storage).
CREATE TABLE readings_5m (
    bucket INTEGER NOT NULL,              -- Unix seconds, UTC, start of the 5 minutes
    series_id INTEGER NOT NULL,
    n INTEGER, errors INTEGER,            -- good reads, failed reads
    sum REAL, min REAL, max REAL, last REAL,  -- of the good reads only
    PRIMARY KEY (bucket, series_id)
) WITHOUT ROWID;

-- The same columns, kept with no end date: SQL over all of history.
CREATE TABLE readings_hourly ( /* same columns */ ) WITHOUT ROWID;

-- In readings/YYYY-MM.db, one file per month, kept 13 months:
-- each closed day of a series at 5-minute detail, as one DEFLATE blob.
CREATE TABLE readings_archive (
    series_id INTEGER NOT NULL,
    day INTEGER NOT NULL,                 -- Unix seconds, UTC midnight
    data BLOB NOT NULL,                   -- columns: offsets, n, errors, sum, min, max, last
    PRIMARY KEY (series_id, day)
) WITHOUT ROWID;

CREATE TABLE components (
    device_id INTEGER NOT NULL,
    name TEXT NOT NULL,
    level TEXT NOT NULL,                  -- ok, warn, error, stale
    message TEXT,
    since DATETIME NOT NULL,
    last_seen DATETIME NOT NULL,
    PRIMARY KEY (device_id, name)
);

CREATE TABLE component_changes (
    device_id INTEGER NOT NULL,
    name TEXT NOT NULL,
    level TEXT NOT NULL,
    message TEXT,
    at DATETIME NOT NULL
);
```

Readings follow the events pattern. The request writes to an ingest table,
and the processor folds the rows into buckets in one transaction, as it does
for `endpoint_stats`.

An event with `context.device` updates that device's `last_seen`. The issue
page counts the devices of an issue, as `GetIssueReach` counts users today:
"on 3 of 12 devices".

## Server ingest

New, with the app key:

```bash
curl -X POST https://logs.example.com/api/v1/readings \
  -H "Authorization: Bearer <app key>" \
  -H "Content-Type: application/json" \
  -d '{"device": "greenhouse-1", "values": {"temperature": 21.3, "battery": 87}, "units": {"temperature": "°C", "battery": "%"}}'
```

- An array is a batch, the same as `/api/v1/events`.
- `label` and `via` are optional. The latest value wins.
- `{"device": "rover-07", "status": "goodbye", "reason": "docked"}` is a goodbye.
- `{"device": "0x00158d...", "status": "offline"}` is a hub that saw a device go.
- `components: {"lidar": {"level": "error", "message": "no data"}}` sets components.

A failed read is `null`, with an optional reason in `errors`:

```json
{"device": "greenhouse-1",
 "values": {"temperature": null, "humidity": 45},
 "errors": {"temperature": "DHT22: checksum failed"}}
```

- NaN, infinity, a string, and a value outside the physical range of its unit
  also count as a failed read: a % below 0 or above 100, a temperature below
  absolute zero. The server knows these ranges by unit, and nothing about
  sensor models.
- A failed read adds 1 to the bucket's `errors` and never touches its values,
  so a broken sensor does not bend the baseline or the chart.
- LogNorth writes an event only when a series starts failing and when it
  recovers ("temperature recovered after 40 min, 480 failed reads"). The
  reason groups into an issue across devices: "DHT22: checksum failed, on 3
  of 40 sensors". A series that fails every 5 seconds makes 2 events, not
  17,000 a day.
- A sentinel such as -127 °C from an unplugged DS18B20 is a valid number to
  the server. The preset that knows the sensor turns it into `null`. Without
  a preset, "stuck" and "leaves its normal" catch it.

Changed: `/otel/v1/metrics` stops dropping data. A gauge or a sum becomes a
reading, with its unit. The device is `service.instance.id`, else
`host.name`. Histograms stay dropped.

So a device that can send HTTPS works with no LogNorth code on it:

```cpp
// ESP32, Arduino
HTTPClient http;
http.begin("https://logs.example.com/api/v1/readings");
http.addHeader("Authorization", "Bearer " LOGNORTH_KEY);
http.addHeader("Content-Type", "application/json");
http.POST("{\"device\":\"greenhouse-1\",\"values\":{\"temperature\":" + String(t) + "}}");
```

## `lognorth-device`

A Go binary that uses only the standard library. It runs as a systemd service
on a Linux device or a gateway. Builds: `linux/amd64`, `linux/arm64`,
`linux/arm` (GOARM=7, for 32-bit Pi OS), and `linux/mipsle` (OpenWrt).

It lives in the lognorth repo as `cmd/lognorth-device`, a second binary next
to the server. One repo gives one release and one version, so a device always
speaks the API of the server it ships with.

- **A second binary, not a mode of the server.** The server carries gorm,
  SQLite, cartridge, and the web UI. The device binary carries only the
  standard library and `internal/wire`.
- **`internal/wire`** holds the request types of `/api/v1/events` and
  `/api/v1/readings`, with no dependency. The server's ingest and the device
  binary both use it, so the API is defined in one place.
- **The asset name is `lognorth-device-linux-<arch>`. Never
  `lognorth-linux-<arch>`.** Servers of the older installer update themselves
  from the asset whose name is exactly `lognorth-linux-<arch>` (matcha
  `selfupdate.go`). A device binary under that name would replace their
  `lognorth` command.
- **Only the lognorth repo gets these assets.** The `lognorth-releases` mirror
  gets none, because old servers read that mirror.
- **It ships on the train** with the server. A device never updates on its
  own. The owner runs `lognorth-device update`, so a robot never changes its
  software while it works.
- **The repo kind changes.** `go-docker-image` gets a new parameter: extra
  binaries to attach to a release. Per the repo rules, change the template,
  `repos/audit.rb`, and CLAUDE.md in the same session.

north stays a separate binary with a different job:

| | north | lognorth-device |
|---|---|---|
| Runs on | a laptop | a device or a gateway |
| Key | the agent key: it reads | the app key: it writes |
| Runs as | a command | a service |
| Updates | itself, from `releases/latest` | only when the owner runs `lognorth-device update` |

### What it does in every mode

- **Buffers on disk** in `/var/lib/lognorth-device/spool`, up to 1 GB. When the
  spool is full, it drops the oldest data first, and counts the drops as the
  reading `device:dropped`.
- **Sends** a gzip batch every 5 seconds or every 500 items. It backs off on
  429 and 503 and obeys `Retry-After`.
- **Checks in** every 60 seconds with host readings from `/proc` and `/sys`:
  CPU temperature, load, free disk, free memory.
- **Says goodbye** on SIGTERM, so a clean shutdown sends no alert.

### Sources

Each source is a section in one config file, `/etc/lognorth-device.conf`. The
format is INI, read by about 60 lines of our own code, so it needs no
dependency.

```ini
[lognorth]
url = https://logs.example.com
key = lgn-...
device = rover-07                  ; default: the hostname

[local]                            ; on by default
listen = 127.0.0.1:4318

[journald]
priority = err                     ; err and worse become error events

[mqtt]
broker = mqtt://localhost:1883
preset = zigbee2mqtt

[homeassistant]
url = http://homeassistant.local:8123
token = ...
```

| Source | Reads | Notes |
|---|---|---|
| `local` | LogNorth JSON and OTLP on `127.0.0.1:4318`, with the server's paths | 4318 is the OTLP default, so an OTel SDK on the device sends here with no configuration. The ROS bridge posts here. `listen = :4318` turns a Pi into a LAN gateway for microcontrollers that can't do TLS. It then asks for the app key |
| `host` | `/proc`, `/sys` | always on |
| `journald` | `journalctl -f -o json` | a subprocess, so it needs no libsystemd |
| `file` | lines of a log file | for programs that write files |
| `pipe` | lines on stdin. `name=value` lines become readings, other lines become events | `cat /dev/ttyUSB0 \| lognorth-device pipe --device arduino-1` covers serial and custom scripts |
| `mqtt` | a broker, with a preset | our own subscribe-only MQTT 3.1.1 client: QoS 0 and 1, about 400 lines |
| `homeassistant` | `GET /api/states` every 60 s | polls, so it needs no websocket. `unavailable` is offline. Uses `last_reported` for check-ins |
| `mavlink` | UDP 14550 | our own MAVLink v2 parser for 4 messages: `HEARTBEAT`, `SYS_STATUS`, `STATUSTEXT`, `BATTERY_STATUS` |

### MQTT presets

| Preset | Device key | Readings | Online and offline |
|---|---|---|---|
| `zigbee2mqtt` | IEEE address, from `bridge/devices` | each number in `zigbee2mqtt/<name>`, units from the device definition | `<name>/availability` |
| `tasmota` | the topic | each number in `tele/<topic>/SENSOR`, nested names joined with `.` | `tele/<topic>/LWT` |
| `esphome` | the node name | `<node>/sensor/<name>/state` | `<node>/status` |
| `ttn` | the device id | `uplink_message.decoded_payload` of `v3/<app>/devices/<id>/up` | none. Uses quiet |
| `chirpstack` | the DevEUI | `object` of `application/<id>/device/<eui>/event/up` | none. Uses quiet |
| `generic` | a topic segment you choose | each number in a JSON payload, or a payload that is a number | an LWT topic you choose |

A preset is about 50 lines that map a topic to a device and a payload to
readings. `ttn` and `chirpstack` connect to a cloud broker or a broker on the
LAN, so `lognorth-device` can run on any machine that reaches them.

### MAVLink mapping

| Message | Becomes |
|---|---|
| `HEARTBEAT` | a check-in. `system_status` CRITICAL or EMERGENCY sets the component `system` to error |
| `SYS_STATUS` | one component for each sensor bit (`gps`, `gyro`, `mag`, ...), from the present, enabled, and health bitmasks. `battery_remaining` is the reading `battery` |
| `STATUSTEXT` | an event. Severity ERROR and worse sets `error` |
| `BATTERY_STATUS` | readings `battery.voltage`, `battery.current` |

## `lognorth_ros`

A ROS 2 package (ament_python) with one node. It uses only `rclpy` and the
standard library. It targets the ROS 2 LTS releases. ROS 1 is out: Noetic
reached its end of life in 2025.

```bash
ros2 run lognorth_ros bridge --ros-args -p topics:="['/scan', '/odom', '/camera/image_raw']"
```

| ROS source | Becomes |
|---|---|
| `/rosout`, WARN and worse | an event. ERROR and FATAL set `error`, `error_class` (the node), `error_file`, `error_line`, `error_caller` |
| `/diagnostics` status | a component (OK, WARN, ERROR, STALE), and its numeric values as readings `diag:<status>:<key>` |
| the node list, every 10 s | a component `node:<name>` at ok |
| the `topics` parameter | the reading `hz:<topic>`, from raw subscriptions, so the bridge deserializes no message |
| `sensor_msgs/BatteryState` | the reading `battery` |
| each `<action>/_action/status` topic, found by name | an operation of kind `action`: each goal's end (SUCCEEDED, CANCELED, ABORTED) and its time from accepted to end |
| the node starts | `Release <version> started`, so the release marks of today show deploys on robots |

The bridge posts to `lognorth-device` on localhost. It has no buffer:
`lognorth-device` does the buffering.

Repo `lognorth-ros`, a new repo kind `ros-package`: CI runs `colcon build` and
`colcon test` in the `ros:jazzy` container, and a tag releases on GitHub. A
rosdistro release (`apt install ros-jazzy-lognorth-ros`) comes when users ask.

## Packages

Ranked by devices covered for each line of code:

| Package | Covers | New repo kind |
|---|---|---|
| Server: readings, devices, components | any device that can send HTTPS or OTLP | no |
| Docs recipes: curl, ESP32, MicroPython, Telegraf | microcontrollers, cron, industrial through Telegraf | no |
| `lognorth-device`, in the lognorth repo | Linux boards, gateways, MQTT hubs, Home Assistant, MAVLink, serial | no. `go-docker-image` gets an "extra binaries" parameter |
| `lognorth-ros` | ROS 2 robots | yes (`ros-package`). A ROS workspace clones the repo into `src/`, so a separate repo keeps the Go and React code out of it |
| Home Assistant add-on | HA OS users, who can't install a binary | yes. HA reads an add-on repo by its own layout (`repository.yaml` at the root) |
| Arduino and MicroPython libraries | nothing new: they wrap the recipe | yes. Only when users ask |

## Detectors

Each detector starts with a scenario test in `internal/alerts` that replays 4
weeks of history through the real detectors and sender. Each records an
`Alert`, and `alerts.Deliver` sends it, as today.

- **Quiet:** no data for longer than the device's own normal gap (p99 of its
  gaps over 7 days, at least 3 minutes), and no goodbye. A hub's `offline`
  is quiet now: there is no wait. When half or more of an app's devices go
  quiet within 5 minutes, LogNorth sends one alert for the site ("9 of 12
  devices quiet since 09:40"), because the router or the hub is the cause.
- **Quiet series:** the device still reports, but one series stops: a probe
  came off a board that still runs. The same rule as quiet, for each series.
- **Failed reads:** the share of failed reads in a bucket, against the
  series' own normal, with the p-chart of the endpoint spike check. A read is
  a request, and a failed read is a 5xx. A DHT22 that fails 3% of its reads
  every day never alerts. One that fails 40% does.
- **Stuck:** a reading has the same value in 10 of 12 buckets with data (one
  hour), and the same series changed within an hour in 95% of hours over 7
  days.
- **Leaves its normal:** the 5-minute mean against the same time of day over 7
  days, as median ± k × 1.4826 × MAD (the math of `IsSilence`). 3σ goes to
  the digest. 5σ also needs a real change, as the endpoint check does. A
  sensor topic that slows down (`hz:/scan` at 2, normally 10) is this case.
- **Crosses a limit:** the one setting. A freezer above -10 °C. Physics sets
  this limit, so a fixed number is right here.
- **Component fails:** a component goes to error or stale, and it was ok 95%
  of the last 7 days. Warn goes to the digest.
- **Component is stale:** LogNorth hears nothing from a component for 3 of its
  intervals while the device is online. A ROS node that disappears is this
  case.
- **Errors:** the existing issues, new errors, and regressions, with the
  devices of each issue.

Late data: the detectors check a bucket once, a minute after it ends. A reading
that arrives more than 10 minutes late goes into the buckets and the
baselines, and never alerts. A new error that arrives late still alerts as a
new error, and the email says when it happened.

## Screens

A `devices` tab shows only when an app has devices.

```
rover-fleet                       1 issues  2 logs  3 endpoints  4 [devices]
─ devices  11 of 12 checked in ─────────────────────────────────────────────
● rover-01   ros     2s ago     battery 81%   hz:/scan 10.0   all components ok
● rover-02   ros     4s ago     battery 64%   hz:/scan  9.9   all components ok
○ rover-07   ros     quiet 14m  battery 12%   hz:/scan  2.1   lidar stale, node:/nav2 gone
● drone-01   mavlink 1s ago     battery 90%                   gps warn
```

The device page has a header (last seen, `via`, an online strip like the
uptime strip), its components, its readings (a 24h or 7d line with a min-max
band), and its issues and logs. Red means an alert against its own history,
or a crossed limit.

## MCP

Two new read-only tools: `list_devices` (last seen, quiet, components not ok,
readings out of normal) and `device_timeline` (readings, component changes,
quiet periods, and errors for one device). Update the plugin skill and north
in the same release.

## Design target

One install handles 100 devices with 20 readings each: 2,000 series.

- `readings_5m`, 8 days: 2,000 × 288 × 8 ≈ 4.6M rows, 175 to 260 MB.
- `readings_hourly`, no end date: 17.5M rows a year, about 0.7 GB a year.
- `readings_archive`, 13 months: about 3.3 GB a year.
- About 4 GB a year in all.
- Each `lognorth-device` sends a batch every 5 seconds: 20 requests a second.

## Storage

SQLite holds this workload in three tiers. The data is buckets, not raw
samples, so a series costs the same at 10 Hz and at once an hour. Fusionaly
proved this pattern: it keeps hourly stats with no end date, and can rebuild
them from its events.

| Tier | Holds | Kept | Where | Read by |
|---|---|---|---|---|
| Hot | `readings_5m` rows, key `(bucket, series_id)` | 8 days | the main file | the detectors, the last week of a chart |
| History | `readings_hourly` rows | with no end | the main file | SQL, MCP, long charts |
| Detail | `readings_archive`: one DEFLATE blob per series and day | 13 months | `readings/YYYY-MM.db`, one file per month | a chart at 5-minute detail, past 8 days |

- **A month file is written once.** The cleanup job packs each closed day
  into the month file. Two days after a month ends, the file stops changing.
  Retention deletes a whole file, so there is no `DELETE` and no `VACUUM`.
  A backup copies each closed file once. Litestream streams only the main
  file.
- **One file per date range, not one per device.** The detectors read every
  series at once, every 5 minutes. With one file per device, each check would
  open 100 files. A fleet query would join 100 files.
- **The history tier keeps SQL.** A blob is opaque to SQL. The hourly rows are
  not, so an agent can still ask "the mean temperature of March" with SQL.

### Measured on hq

Intel N100, SQLite 3.45 in WAL mode, `synchronous=NORMAL`, 2,000 series.

The write file, 8 days of 5-minute buckets, after `ANALYZE`:

| | Key `(series_id, bucket)` | Key `(bucket, series_id)` |
|---|---|---|
| One processor run: 2,000 upserts and 2,000 last values | 99 ms | 12 ms |
| WAL for each run | 8.2 MB | 0.1 MB |
| WAL a day, one run every 5 s | about 140 GB | about 1.7 GB |
| Detector query: 7 days at one time of day, every series | 38 ms | 7 ms |
| Chart query: one series, 8 days | 1.5 ms | 9.9 ms |

Chasen's Litestream streams the WAL to the replica, so the key order decides
the backup traffic. Text times made the same file 42% bigger, so buckets are
Unix seconds.

Closed buckets, one week, with data shaped like sensors (temperatures with a
daily cycle at 0.1 resolution, topic rates near 10 Hz, batteries in 1%
steps):

| Store | MB a week | GB a year | Chart: one series, one week | New dependency |
|---|---|---|---|---|
| SQLite rows | 153 | 7.9 | 1.0 ms (series first) | none |
| SQLite day blobs, DEFLATE | 63 | 3.3 | 0.4 ms | none (`compress/flate`) |
| DuckDB file | 43 | 2.2 | 4.3 ms | DuckDB, CGO |
| Parquet, ZSTD, read by DuckDB | 12 | 0.6 | 3.5 ms | DuckDB or a Parquet library |

Byte-shuffling the floats before DEFLATE made the blobs bigger (82 MB a
week), so the blobs store plain columns.

The data is synthetic. Measure again on the demo's real devices before the
format is final.

### Decisions

- **DuckDB: not now.** Against the day blobs it saves 1.5 times, and it costs
  a second engine, a second SQL dialect, CGO, and a memory limit to tune.
- **Parquet is the real gain, at 5 times smaller than the blobs.** It is the
  next format for the detail tier when an install's archive passes about
  20 GB. The month files are immutable, so a month can move to Parquet, or to
  S3 storage, with no change to the hot tier.
- **The device keeps no SQLite.** The server's driver (`mattn/go-sqlite3`)
  needs CGO, and the device binary cross-compiles to 4 targets with the
  standard library only. The spool is append-only files. It holds data in
  memory and writes to disk only when a send fails, so a Pi's SD card sees
  writes only while the Pi is offline.
- **The ingest table stays.** A request writes its batch as one row before it
  answers 200, as for events. So a crash loses no reading that a device was
  told is stored.

Raw high-rate telemetry stays out: a 100 Hz IMU on 10 topics is 86M rows a
day for one robot.

## Agents

Agents come before devices, and share the device model: a scheduled agent
checks in like a device, and tokens per run is a reading.

- `/otel/v1/traces` keeps three kinds of span: spans with `gen_ai.*`
  attributes, spans with an error status, and root spans. It drops the rest.
- A root span becomes an operation of kind `conversation`, and a tool span
  an operation of kind `tool` (see "Work"). The run is
  `gen_ai.conversation.id`, else the trace id.
- An event with no path keys on `context.operation`, so the endpoints page,
  the detectors, and `list_endpoints` cover operations.
- Loop detector: in one trace, one operation runs more than `max(10, 5 × its
  p95 per trace over 7 days)`. One alert per operation per hour.
- LogNorth drops message content (the prompts and the answers). It keeps
  names, token counts, durations, and errors.

## Work units

Each unit ships alone, in its own commits, and is done when its check passes.
Units 1 to 3 are LogNorth (apps and agents). Units 4 to 12 build the devices
interface, and unit 12 is its home page.

Each unit ships dark, behind an env flag that is off by default, so the
current version keeps its behavior on every install that does not set it.
Units 1 to 3 are behind `LOGNORTH_AGENTS=true` (`config.AgentsOn`). Our own
servers turn a flag on in `~/Code/services/<app>/chasen.yml`. The flag goes
when the unit ships to everyone.

| # | Unit | Needs | Done when |
|---|---|---|---|
| 1 | **Agent spans.** `/otel/v1/traces` keeps the spans with `gen_ai.*` attributes as events. An event with no path keys on `context.operation` | | an OTel GenAI agent's tool calls and model calls show on the endpoints page, with p95 and failures |
| 2 | **Operation kinds.** The kind table, a `kind` column, the words of each kind | 1 | an agent's tab says "conversations" |
| 3 | **Conversations.** The run is `gen_ai.conversation.id`. The loop detector | 1 | scenario: a loop sends one email |
| 4 | **Devices and readings.** `/api/v1/readings`, OTLP metrics, devices, series, the hot buckets, status, quiet | | scenarios: quiet sends one email, goodbye none, 9 of 12 quiet one site alert |
| 5 | **Reading detectors.** Failed reads, quiet series, stuck, leaves its normal, limits | 4 | a scenario for each |
| 6 | **Device screens.** The devices tab, the device page, `list_devices`, `device_timeline` | 4 | |
| 7 | **Storage tiers.** Hourly rows, month archive files | 4 | a chart reads 13 months |
| 8 | **`cmd/lognorth-device`.** `local`, `host`, the spool, goodbye, `journald`, the release assets | 4 | a Pi offline for an hour loses no data |
| 9 | **MQTT presets** | 8 | Zigbee2MQTT and Mosquitto in Docker on hq |
| 10 | **Robots.** Components, `lognorth-ros` | 4, 8 | Gazebo: stop the lidar node, get one email |
| 11 | **Hubs and vehicles.** `homeassistant`, `mavlink`, `pipe`, the HA add-on | 8 | |
| 12 | **The home grid** | 2, 4 | |

Unit 1 comes first. It needs no new table and no new dependency (the OTLP
protos are in `go.mod`), and the endpoints page, the issues, and the detectors
take it as it is. Its scope is narrow: only spans with `gen_ai.*` attributes,
so an OTel web app that sends logs and traces does not count each request
twice.

## Not supported

- Video, images, rosbags, point clouds, 3D, fleet maps.
- Commands to a device, teleoperation, software updates to a fleet.
- High-rate raw telemetry. A 100 Hz IMU stream is a rate and a few readings,
  not 100 events a second.
- Modbus, OPC UA, Sparkplug B in our code. Telegraf covers them.
- An MQTT broker, or a ROS or MAVLink dependency, in the server.
- A second price for fleets. One price.

## Risks

- **Each preset is a format to maintain.** Zigbee2MQTT, Tasmota, and Home
  Assistant change their payloads. Each preset gets a test with a real
  payload captured from that project, and a version note.
- **One key per app.** A stolen device leaks the app key. That key writes but
  never reads. Rotate it per app. Keys per device come later.
- **A LAN gateway accepts plain HTTP.** `listen = :4318` is off by default, it
  asks for the app key, and the docs say that the LAN can see the key.
- **The word "endpoint".** It is in the UI, two MCP tool names, north, and the
  plugin. Keep the tool names, and widen what they cover.

## Open questions

1. Which real hardware do we test on? Proposal: one Pi 5 with
   `lognorth-device`, one ESP32 and one Zigbee sensor through Zigbee2MQTT, the
   TurtleBot 4 simulation in Gazebo, and the PX4 SITL simulator, both in
   Docker on hq.
2. Does the HA add-on come with `lognorth-device`, or after it? The add-on
   reaches the most homes, but it is a new repo kind.
3. Should a gateway's own devices show under the gateway on the devices tab,
   or as a flat list?
