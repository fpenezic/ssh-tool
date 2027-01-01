// Thin TS facade over Wails-generated bindings.
//
// We define plain-object interfaces here rather than re-using the
// auto-generated classes (which carry a `convertValues` member that TS
// treats as required). That lets call sites write object literals freely.

import * as G from "../../bindings/ssh-tool/app.js";
import { recordNetworkVia } from "./networkVia";

// Connect results may carry network_via (the WireGuard profile the
// first hop actually dialed through). Stash it so SessionStore.add
// can decorate the tab - the add always runs after this resolves.
function recordVia<T extends { session_id: string; network_via?: string }>(r: T): T {
  recordNetworkVia(r.session_id, r.network_via);
  return r;
}

// Wails v3 bindings declare Promise<T | null> for every call: Go nil
// returns map to JS null. Our app rarely tolerates a null payload (it
// would mean the IPC method returned a nil pointer without erroring),
// and existing callsites pre-date the new signature. nn() strips the
// null from a CancellablePromise so casts stay terse.
function nn<T>(p: PromiseLike<T | null>): Promise<T> {
  return Promise.resolve(p).then((v) => {
    if (v === null || v === undefined) {
      throw new Error("backend returned null");
    }
    return v;
  });
}

// Main window chrome: compact title bar pref vs what this window started
// with (the pref applies on restart). See app_window_prefs.go.
export interface WindowChrome {
  compact_title_bar: boolean;
  active: boolean;
  os: string;
}

export interface JumpHostSpec {
  hostname: string;
  port?: number;
  username?: string;
  auth_ref?: string;
  // A saved connection used as this hop; the other fields are then ignored
  // and the connection's own settings (and jump chain) apply at connect.
  connection_id?: string;
  // Filled in by the backend's expansion only (resolved previews).
  name?: string;
  via?: JumpHostSpec;
}

export interface JumpHostOverride {
  kind: "none" | "chain";
  chain?: JumpHostSpec;
}

export interface InheritableSettings {
  username?: string;
  port?: number;
  auth_ref?: string;
  // Bitwarden / KeePass credential whose item TOTP answers the server's
  // verification-code question; "" stops an inherited one.
  otp_ref?: string;
  // Switch user after login (sudo -iu / su -); "" stops an inherited one.
  become_user?: string;
  become_method?: string;
  // Credential whose password answers the prompt; unset = the connection's own.
  become_auth_ref?: string;
  jump_host?: JumpHostOverride;
  ssh_options?: Record<string, string>;
  env_vars?: Record<string, string>;
  color_tag?: string;
  broadcast_group_id?: string;
  keepalive_interval?: number;
  terminal_type?: string;
  initial_command?: string;
  initial_command_line_delay_ms?: number;
  auto_reconnect?: boolean;
  verbose?: boolean;
  probe_liveness?: boolean;
  vnc_enabled?: boolean;
  vnc_port?: number;
  vnc_use_tunnel?: boolean;
  vnc_default?: boolean;
  // "" = explicitly direct (breaks an inherited profile); id = a
  // network_profiles row; absent = inherit.
  network_profile_id?: string;
  // Tunnel manager: the connection runs as a shell-less tunnel (no tab)
  // and, with tunnel_autostart, starts with the app. Absent = inherit.
  tunnel_only?: boolean;
  tunnel_autostart?: boolean;
  // Kafka tab (internal/kafka). kafka_use_tunnel absent resolves to true;
  // kafka_credential_ref "" stops an inherited one.
  kafka_enabled?: boolean;
  kafka_bootstrap?: string;
  kafka_use_tunnel?: boolean;
  kafka_default?: boolean;
  kafka_read_only?: boolean;
  kafka_tls?: boolean;
  kafka_tls_skip_verify?: boolean;
  kafka_sasl?: string;
  kafka_credential_ref?: string;
  // Database tab (internal/dbx). db_use_tunnel absent resolves to true;
  // db_credential_ref "" stops an inherited one.
  db_enabled?: boolean;
  db_engine?: string;
  db_addr?: string;
  db_name?: string;
  db_use_tunnel?: boolean;
  db_default?: boolean;
  db_read_only?: boolean;
  db_query_timeout?: number;
  db_tls?: string;
  db_credential_ref?: string;
  // Databases listed under the connection; a field left out takes the db_*
  // value above. Connection-only (not inherited).
  db_targets?: DbTarget[];
  // The connection's own database: its name in the tree / on its tab, and
  // whether it shows as a row under the connection (absent = shown).
  db_label?: string;
  db_in_tree?: boolean;
  // The default database: a db_targets id, absent = the connection's own.
  db_default_target?: string;
  // Production or otherwise critical: off limits to the LLM, writes and
  // deletes confirmed. Inherited; false on a connection opts it out.
  sensitive?: boolean;
  // Parked: greyed out in the tree, cannot be opened and hidden from the
  // LLM until enabled again. Inherited; false on a connection opts it out.
  // Never sent to a catalog.
  disabled?: boolean;
  confirm_open?: boolean;
  shell_ssh?: boolean; // absent = on, unless Sensitive (shellReach.ts)
  llm_sudo?: boolean;
  kafka_in_tree?: boolean; // absent = shown
}

export interface Folder {
  id: string;
  parent_id: string | null;
  name: string;
  sort_order: number;
  settings: InheritableSettings;
  icon_image_id: string | null;
  icon_name: string | null;
  icon_color: string | null;
  created_at: number;
  updated_at: number;
  // Catalog origin (shared connection catalog): set on rows a catalog
  // owns; catalog_id alone marks a catalog's root folder. See catalog.ts.
  catalog_id?: string;
  remote_uuid?: string;
  remote_rev?: number;
  catalog_state?: string; // "" in the catalog, "removed" when it left with local data
  /** Only the outline of a catalog folder this user cannot open. */
  catalog_skeleton?: boolean;
  catalog_writable?: boolean;
}

export interface Connection {
  id: string;
  folder_id: string | null;
  name: string;
  hostname: string;
  sort_order: number;
  // "ssh" (default) or "local". A local connection spawns a local PTY
  // running overrides.initial_command instead of dialing SSH.
  protocol: string;
  // Shell for a local connection: null = auto, else bash/zsh/sh/
  // powershell/cmd/wsl. Ignored for SSH connections.
  local_shell_kind?: string | null;
  local_shell_dir?: string | null;
  overrides: InheritableSettings;
  tags: string[];
  notes: string;
  open_hidden?: boolean;
  favorite: boolean;
  icon_image_id: string | null;
  icon_name: string | null;
  icon_color: string | null;
  last_used_at: number | null;
  created_at: number;
  updated_at: number;
  password_vault_key?: string;
  vnc_password_vault_key?: string;
  // Catalog origin (shared connection catalog): set on rows a catalog
  // owns; catalog_id alone marks a catalog's root folder. See catalog.ts.
  catalog_id?: string;
  remote_uuid?: string;
  remote_rev?: number;
  catalog_state?: string; // "" in the catalog, "removed" when it left with local data
}

export interface ResolvedSettings {
  hostname: string;
  username: string | null;
  port: number;
  auth_ref: string | null;
  otp_ref: string | null;
  jump_host: JumpHostSpec | null;
  ssh_options: Record<string, string>;
  env_vars: Record<string, string>;
  color_tag: string | null;
  broadcast_group_id: string | null;
  keepalive_interval: number;
  terminal_type: string;
  initial_command: string;
  initial_command_line_delay_ms: number;
  auto_reconnect: boolean;
  verbose: boolean;
  vnc_enabled: boolean;
  vnc_port: number;
  vnc_use_tunnel: boolean;
  vnc_default: boolean;
  network_profile_id: string | null;
  tunnel_only: boolean;
  tunnel_autostart: boolean;
  kafka_enabled: boolean;
  kafka_bootstrap: string;
  kafka_use_tunnel: boolean;
  kafka_default: boolean;
  kafka_read_only: boolean;
  kafka_tls: boolean;
  kafka_tls_skip_verify: boolean;
  kafka_sasl: string;
  kafka_credential_ref: string | null;
  db_enabled: boolean;
  db_engine: string;
  db_addr: string;
  db_name: string;
  db_use_tunnel: boolean;
  db_default: boolean;
  db_read_only: boolean;
  db_query_timeout: number;
  db_tls: string;
  db_credential_ref: string | null;
  db_targets: DbTarget[] | null;
  db_label: string;
  db_default_target: string;
  sensitive: boolean;
  disabled: boolean;
  confirm_open: boolean;
}

export interface DbTarget {
  id: string;
  name: string;
  engine?: string;
  addr?: string;
  database?: string;
  credential_ref?: string;
  read_only?: boolean;
  tls?: string;
  use_tunnel?: boolean;
  in_tree?: boolean; // absent = shown under the connection
  // Only adjusts the database of the same id a folder lists (hide it,
  // another login on this host); dropped when no folder lists it.
  override?: boolean;
}

// ----- Database (app_db.go / internal/dbx) -----

export type DbEngine = "postgres" | "mysql" | "clickhouse" | "opensearch" | "redis" | "oracle" | "mssql" | "db2";

// Engine names and default ports, as the settings and badges show them.
export const DB_ENGINES: { value: DbEngine; label: string; short: string; port: number }[] = [
  { value: "postgres", label: "PostgreSQL", short: "PostgreSQL", port: 5432 },
  { value: "mysql", label: "MySQL / MariaDB", short: "MySQL", port: 3306 },
  { value: "oracle", label: "Oracle", short: "Oracle", port: 1521 },
  { value: "mssql", label: "SQL Server (MSSQL)", short: "SQL Server", port: 1433 },
  { value: "db2", label: "IBM Db2", short: "Db2", port: 50000 },
  { value: "clickhouse", label: "ClickHouse (HTTP)", short: "ClickHouse", port: 8123 },
  { value: "opensearch", label: "OpenSearch / Elasticsearch", short: "OpenSearch", port: 9200 },
  { value: "redis", label: "Redis / Valkey", short: "Redis", port: 6379 },
];

export function dbEngineInfo(engine: string | null | undefined) {
  return DB_ENGINES.find((e) => e.value === engine) ?? DB_ENGINES[0];
}

export interface DbHandleInfo {
  id: string;
  connection_id: string;
  // The database listed under the connection this tab is on ("" = the
  // connection's own).
  target_id: string;
  target_name: string;
  name: string;
  engine: DbEngine;
  addr: string;
  database: string;
  user: string;
  // "tunnel" | "jump:<host>" | "direct"
  transport: string;
  // SSH session state of a tunnel transport (see KafkaClusterInfo).
  state: string;
  error?: string;
  // Why the server stopped answering its last check (absent = answering).
  down?: string;
  read_only: boolean;
  sensitive: boolean;
  tls: string;
}

export interface DbServerInfo { engine: DbEngine; version: string; user: string; database: string }
export interface DbDatabase { name: string; size_bytes: number; system: boolean }
export type DbObjectKind = "table" | "view" | "matview" | "foreign" | "sequence";
export interface DbObject {
  schema: string;
  name: string;
  kind: DbObjectKind;
  rows: number;
  size_bytes: number;
  system: boolean;
  comment?: string;
}
export interface DbColumn {
  name: string;
  type: string;
  nullable: boolean;
  default: string | null;
  key?: string;
  extra?: string;
  comment?: string;
}
// columns pairs with ref_columns in key order; ref_database / ref_schema /
// ref_table name the referenced table the way dbBrowse takes it.
export interface DbForeignKey {
  name: string;
  def: string;
  // The table holding the key, when it is not the one described
  // (dbReferencedBy).
  database?: string;
  schema?: string;
  table?: string;
  columns?: string[];
  ref_database?: string;
  ref_schema?: string;
  ref_table?: string;
  ref_columns?: string[];
}
// A schema's tables and foreign keys, for its ER diagram (dbSchemaGraph).
export interface DbGraphColumn {
  name: string;
  type: string;
  key?: boolean; // part of the primary key
  nullable?: boolean;
}
export interface DbGraphTable {
  name: string;
  columns: DbGraphColumn[];
}
export interface DbSchemaGraph {
  tables: DbGraphTable[];
  foreign_keys: DbForeignKey[];
}
// One equality of a filtered browse; a null value is IS NULL.
// One condition of a filtered browse: op "" is =; a null value is IS NULL
// (IS NOT NULL with <>).
export type DbCondOp = "" | "=" | "<>" | "<" | ">" | "<=" | ">=" | "LIKE" | "NOT LIKE";
export interface DbCond { column: string; value: string | null; hex?: boolean; op?: DbCondOp }
// A server-side sort key.
export interface DbOrder { column: string; desc?: boolean }
export interface DbIndex { name: string; columns: string[]; unique: boolean; primary: boolean; def?: string }
export interface DbTableDetail {
  schema: string;
  name: string;
  kind: DbObjectKind;
  columns: DbColumn[] | null;
  indexes: DbIndex[] | null;
  foreign_keys: DbForeignKey[] | null;
  ddl: string;
  ddl_note?: string;
}
export interface DbResultColumn { name: string; type: string }
export interface DbResult {
  statement: string;
  columns: DbResultColumn[] | null;
  rows: (string | null)[][] | null;
  has_rows: boolean;
  rows_affected: number;
  command?: string;
  truncated: boolean;
  cut_cells: number;
  note?: string;
  duration_ms: number;
  error?: string;
  write: boolean;
}
export interface DbRunResult { results: DbResult[] | null; in_tx: boolean; database: string }
export interface DbStmt { text: string; start: number; end: number }

// ----- Kafka (app_kafka.go / internal/kafka) -----

export interface KafkaClusterInfo {
  id: string;
  connection_id: string;
  name: string;
  bootstrap: string[];
  // "tunnel" | "jump:<host>" | "direct"
  transport: string;
  // SSH session state of a tunnel transport: idle | connecting | connected
  // | error | closed; "" for the others.
  state: string;
  error?: string;
  // Why the brokers stopped answering the last check (absent = answering).
  down?: string;
  read_only: boolean;
  sensitive: boolean;
  security: string;
}

export interface KafkaBroker { id: number; host: string; port: number; rack?: string }

export interface KafkaOverview {
  cluster_id: string;
  controller: number;
  brokers: KafkaBroker[];
  topics: number;
  partitions: number;
}

export interface KafkaTopicSummary {
  name: string;
  partitions: number;
  replication_factor: number;
  internal: boolean;
  messages: number; // -1 = unknown
  under_replicated: number;
  offline: number;
  error?: string;
}

export interface KafkaPartitionInfo {
  partition: number;
  leader: number;
  replicas: number[];
  isr: number[];
  offline: number[];
  start_offset: number;
  end_offset: number;
  error?: string;
}

export interface KafkaConfigEntry {
  name: string;
  value: string;
  source: string;
  override: boolean;
  sensitive: boolean;
}

export interface KafkaTopicDetail {
  name: string;
  internal: boolean;
  replication_factor: number;
  messages: number;
  partitions: KafkaPartitionInfo[];
  configs: KafkaConfigEntry[];
  config_error?: string;
}

export interface KafkaTopicMetrics {
  sampled_at: number;
  messages: number;
  end_offsets: number;
  leader_bytes: number;
  total_bytes: number;
  size_error?: string;
}

// last = the last n of every partition; newest = the newest n of the topic
// as a whole, by record time.
export type KafkaStartMode = "earliest" | "latest" | "last" | "newest" | "offset" | "timestamp";

export interface KafkaConsumeRequest {
  topic: string;
  mode: KafkaStartMode;
  n: number;
  timestamp: number;
  partition: number; // -1 = all
  limit: number; // 0 = none
  stop_at_end: boolean;
  buffer_messages?: number;
  buffer_bytes?: number;
  // Keep only records matching (case-insensitive substrings of the full
  // key / value / a header name or value, all set ones must match). The
  // rest is counted as scanned, not buffered; limit counts matches.
  key_contains?: string;
  value_contains?: string;
  header_contains?: string;
  // The topic tab that started it (a topic can be open in several), so a
  // window adopting the consumers puts each back in its own tab.
  tab?: string;
}

// truncated: text is a 2 KiB preview (snapshot pages); size is the full one.
export interface KafkaPayload { text: string; encoding: "utf8" | "base64"; size: number; truncated?: boolean }

export interface KafkaMessage {
  seq: number;
  partition: number;
  offset: number;
  timestamp: number;
  key: KafkaPayload | null;
  value: KafkaPayload | null;
  headers: { key: string; value: KafkaPayload }[];
  size: number;
}

export interface KafkaConsumeSnapshot {
  state: "running" | "done" | "stopped" | "error";
  error?: string;
  messages: KafkaMessage[];
  received: number; // records kept (all of them without a filter)
  scanned: number; // records read
  dropped: number;
  buffered: number;
  buffer_messages: number; // bounds the buffer holds now (shared per cluster)
  buffer_bytes: number;
  filtering: boolean;
  partitions: number[];
  // A "newest" consumer still reading the partitions to make its pick;
  // nothing is buffered until it is done.
  gathering?: boolean;
}

export interface KafkaPayloadInput { text: string; encoding: "utf8" | "base64" }

export interface KafkaProduceRequest {
  topic: string;
  partition: number; // -1 = partitioner
  key: KafkaPayloadInput | null;
  value: KafkaPayloadInput | null;
  headers: { key: string; value: KafkaPayloadInput }[];
}

export interface KafkaProduceResult { partition: number; offset: number; timestamp: number }

export interface KafkaGroupSummary {
  name: string;
  state: string;
  protocol_type: string;
  members: number;
  lag: number; // -1 = unknown
  topics: string[];
  error?: string;
}

export interface KafkaGroupDetail extends KafkaGroupSummary {
  assignor: string;
  member_list: { id: string; client_id: string; host: string; assigned: Record<string, number[]> }[];
  partitions: {
    topic: string;
    partition: number;
    committed: number;
    end: number;
    lag: number;
    member?: string;
    error?: string;
  }[];
}

export interface KafkaResetGroupRequest {
  group: string;
  topic: string;
  mode: KafkaStartMode;
  n: number;
  timestamp: number;
}

export interface KafkaToolImportSummary {
  folders_created: number;
  connections_created: number;
  connections_skipped: number;
  passwords_stored: number;
  warnings: string[];
}

// ----- Network profiles (userspace WireGuard) -----

export interface WgPeer {
  public_key: string;
  has_psk: boolean;
  endpoint: string;
  allowed_ips: string[];
  keepalive: number;
}

export interface WgProfile {
  id: string;
  name: string;
  mode?: "always" | "auto";
  paused?: boolean;
  addresses: string[];
  dns: string[];
  /** Search domains: the names on the config's DNS line. */
  search_domains?: string[];
  mtu: number;
  peers: WgPeer[];
}

export interface WgStatus {
  profile_id: string;
  running: boolean;
  started_at: number;
  last_handshake: number;
  // The VPN server stopped answering: a connection through it found out.
  silent?: boolean;
  rx_bytes: number;
  tx_bytes: number;
  peers?: number;
}

export interface NetbirdConfig {
  kind: string;
  management_url: string;
  device_name: string;
  setup_key_credential_id: string;
  /** "browser": signs in in the browser instead of with a setup key. */
  login?: "browser";
  mode?: "always" | "auto";
  paused?: boolean;
}

export interface TailscaleConfig {
  kind: string;
  control_url: string;
  hostname: string;
  auth_key_credential_id: string;
  /** "browser": signs in in the browser instead of with an auth key. */
  login?: "browser";
  mode?: "always" | "auto";
  paused?: boolean;
}

export interface OpenConnectConfig {
  kind?: string;
  server: string;
  flavor: "anyconnect" | "fortinet" | "f5" | "gp" | "pulse" | "nc";
  auth_group?: string;
  pins?: string[];
  /** Further gateways, tried in order when the one before does not answer. */
  backups?: { server: string; pins?: string[] }[];
  mtu?: number;
  base_mtu?: number;
  no_udp?: boolean;
  logout_on_idle?: boolean;
  username?: string;
  password_credential_id: string;
  second_username?: string;
  second_password?: "prompt" | "credential" | "totp";
  second_credential_id: string;
  client_cert_credential_id: string;
  mode?: "always" | "auto";
  paused?: boolean;
}

export interface OpenVPNConfig {
  kind?: string;
  /** The .ovpn without its secrets (those are in the vault). */
  config?: string;
  server?: string;
  remotes?: string[];
  auth_user_pass?: boolean;
  static_challenge?: string;
  static_key?: "" | "tls-auth" | "tls-crypt";
  username?: string;
  password_credential_id: string;
  second_password?: "prompt" | "credential" | "totp";
  second_credential_id: string;
  client_cert_credential_id: string;
  mode?: "always" | "auto";
  paused?: boolean;
}

export interface CheckpointConfig {
  kind?: string;
  /** The gateway, host or host:port. */
  server: string;
  /** The gateway's login option id; blank = its username + password one. */
  login_option?: string;
  pins?: string[];
  username?: string;
  password_credential_id: string;
  second_password?: "prompt" | "credential" | "totp";
  second_credential_id: string;
  mode?: "always" | "auto";
  paused?: boolean;
}

/** A profile exposed as a local SOCKS5 proxy (CI runner gateway). */
export interface LocalProxyConfig {
  enabled: boolean;
  /** Part of the shared proxy (one SOCKS for every shared profile). */
  shared?: boolean;

  bind?: string;
  port: number;
  networks?: string[];
  /** DNS suffixes the app proxy sends through this profile by name (and tries short names in). */
  domains?: string[];
}

export interface SharedProxyConfig {
  enabled: boolean;
  bind?: string;
  port: number;
  /** Profile ids in order: the first one whose networks contain a destination takes it. Pinned addresses still win. */
  priority?: string[];
  /** Older single override, read by the backend as priority = [use]. */
  use?: string;
  /** Let the tree's connections with a jump host through (off by default). */
  jump_connections?: boolean;
}

export interface BastionSession {
  /** The hops to the bastion, "a > b". */
  label: string;
  /** Users on it now (0 = idle, closing soon). */
  refs: number;
  /** First hop: "" plain, "tunnel" through a VPN profile, "direct" outside it. */
  via: string;
}

export interface SharedProxyWhich {
  profile: string;
  why: string;
}

export interface CIRunnerConfig {
  url?: string;
  name?: string;
  image?: string;
  /** Imported config.toml, tokens moved to the vault. */
  config_toml?: string;
  /** "name:ip" entries, placed on the gateway. */
  extra_hosts?: string[];
  /** Destinations that never go through a VPN. */
  direct?: string[];
  auto_start?: boolean;
  /** Keep running when the vault locks (it stops by default). */
  keep_on_lock?: boolean;
}

export interface CIRunnerStatus {
  docker: string;
  docker_err?: string;
  desktop: boolean;
  gateway: string;
  runner: string;
  running: boolean;
  tokens: number;
  runners: number;
  last_err?: string;
  started_at?: number;
  busy: boolean;
}

export interface SharedProxyDetails {
  url: string;
  routes: string[];
  profiles: Record<string, number>;
  /** Profile name -> DNS domains the proxy routes by name. */
  domains: Record<string, number>;
  overlaps: string[];
  gateway: string;
  listening: boolean;
}

export interface LocalProxyDetails {
  url: string;
  routes: string[];
  sources: string[];
  /** Domains routed by name; gateway_domains are the ones the gateway reported. */
  domains: string[];
  gateway_domains: string[];
  /** From a WireGuard config's DNS line; ignored when that line has no DNS server. */
  config_domains: string[];
  config_domains_ignored: boolean;
  gateway: string;
  listening: boolean;
}

/** What the OpenConnect / OpenVPN / Check Point helper reports about a live tunnel. */
export interface VpnTunnelInfo {
  flavor: string;
  server: string;
  gateway: string;
  transport: string;
  mtu: number;
  local_mtu: number;
  addresses: string[];
  routes: string[];
  excluded_routes?: string[];
  dns: string[];
  search_domains?: string[];
  split_dns?: string[];
  tunnel_all_dns: boolean;
  cipher?: string;
  banner?: string;
  idle_timeout_s?: number;
  auth_expires?: number;
  reason: string;
}

/** This computer's browser sign-in of a NetBird / Tailscale profile. */
export interface VPNSignIn {
  signed_in: boolean;
  /** Unix seconds, 0 = not known, or it does not end. */
  expires: number;
  expired: boolean;
}

export interface NetworkProfileInfo {
  id: string;
  name: string;
  kind: "wireguard" | "netbird" | "tailscale" | "openconnect" | "openvpn" | "checkpoint";
  mode: "always" | "auto" | "";
  paused: boolean;
  /** Per-profile idle stop override: null = global, -1 never, else minutes. */
  idle_stop_minutes: number | null;
  // When something needs the VPN while it is down: absent = connect it,
  // "ask" = ask first, "manual" = leave it down.
  on_demand?: "ask" | "manual";
  local_proxy: LocalProxyConfig;
  local_proxy_listening: boolean;
  profile: WgProfile;
  netbird?: NetbirdConfig;
  tailscale?: TailscaleConfig;
  openconnect?: OpenConnectConfig;
  openvpn?: OpenVPNConfig;
  checkpoint?: CheckpointConfig;
  /** Only for a profile that signs in in the browser. */
  sign_in?: VPNSignIn;
  status: WgStatus;
  created_at: number;
  updated_at: number;
}

export interface PluginInfo {
  name: string;
  installed: boolean;
  path: string;
  version: string;
  /** NetBird / Tailscale library version inside the helper ("" if unknown). */
  engine_version: string;
  /** Newest helper release this app speaks ("" if it could not be fetched). */
  latest: string;
  update_available: boolean;
  supported: boolean;
  /** Found next to the app's executable, not in the plugins folder: Remove would not touch it. */
  beside_app: boolean;
}

/** plugin_download_progress event payload. */
export interface PluginDownloadProgress {
  name: string;
  phase: "resolve" | "download" | "verify" | "install";
  version?: string;
  read: number;
  total: number;
}

export interface KeepassDatabaseInfo {
  id: string;
  name: string;
  source: "local" | "webdav" | "sftp";
  path: string;
  url: string;
  master_ref: string;
  keyfile_ref: string;
  remote_config: Record<string, string>;
  last_fetched_at: number | null;
  last_etag: string;
  created_at: number;
  updated_at: number;
}

export interface KeepassSaveInput {
  id?: string;
  name: string;
  source: string;
  path?: string;
  url?: string;
  master?: string;
  set_master?: boolean;
  key_file?: string;
  set_key_file?: boolean;
  remote_config?: Record<string, string>;
  remote_pass?: string;
  set_remote?: boolean;
}

export interface KeepassEntryInfo {
  uuid: string;
  title: string;
  username: string;
  has_pass: boolean;
  attachments: string[] | null;
  custom_keys: string[] | null;
  group_path: string;
}

export interface KeepassGroupInfo {
  name: string;
  path: string;
  groups: KeepassGroupInfo[] | null;
  entries: KeepassEntryInfo[] | null;
}

export interface BitwardenServerInfo {
  id: string;
  name: string;
  server_url: string;
  api_key_ref: string;
  master_ref: string;
  network_profile_id: string;
  last_synced_at: number | null;
  last_hash: string;
  created_at: number;
  updated_at: number;
}

export interface BitwardenSaveInput {
  id?: string;
  name: string;
  server_url: string;
  api_key_cred_id: string;
  network_profile_id?: string;
  master?: string;
  set_master?: boolean;
}

// Bitwarden cipher (item) for the picker; decrypted metadata only.
export interface BitwardenCipherInfo {
  id: string;
  name: string;
  username: string;
  type: number;
  is_ssh_key: boolean;
  has_password: boolean;
  has_totp: boolean;
  custom_keys: string[] | null;
  attachments: string[] | null;
}

export interface BitwardenCollectionInfo {
  id: string;
  name: string;
  ciphers: BitwardenCipherInfo[] | null;
}

// A browse node: the personal vault (org_id "") or an organization, holding
// collections plus any uncollected items.
export interface BitwardenGroupInfo {
  org_id: string;
  name: string;
  collections: BitwardenCollectionInfo[] | null;
  ciphers: BitwardenCipherInfo[] | null;
}

export interface InfisicalServerInfo {
  id: string;
  name: string;
  server_url: string;
  api_key_ref: string;
  network_profile_id: string;
  last_used_at: number | null;
  created_at: number;
  updated_at: number;
}

export interface InfisicalSaveInput {
  id?: string;
  name: string;
  server_url: string;
  api_key_cred_id: string;
  network_profile_id?: string;
}

// One selectable secret in the picker: a key at a folder path in an environment.
export interface InfisicalEntryInfo {
  key: string;
  path: string;
  has_value: boolean;
  comment: string;
  is_key: boolean;
}

// One environment (dev / prod ...) with its secrets.
export interface InfisicalEnvInfo {
  name: string;
  slug: string;
  entries: InfisicalEntryInfo[] | null;
}

// A browse node: one project (workspace) holding its environments.
export interface InfisicalGroupInfo {
  project_id: string;
  name: string;
  environments: InfisicalEnvInfo[] | null;
}

export interface RemoteOwner {
  active: boolean;
  machine_name: string;
  kind: string;
  since_unix: number;
  estimate_seconds: number;
}

export interface VncSession {
  session_id: string;
  ws_url: string;
  username: string;
  password: string;
  title: string;
  // How the RFB upstream is reached: "direct", "jump:<host>", "tunnel" or
  // "proxmox". Drives the connecting-status message.
  transport: string;
}

export interface CredentialFolder {
  id: string;
  parent_id: string | null;
  name: string;
  sort_order: number;
  icon_image_id: string | null;
  icon_name: string | null;
  icon_color: string | null;
  created_at: number;
  updated_at: number;
}

// A credential whose external store (KeePass / Bitwarden / Infisical) has
// no registration on this machine (registrations do not sync).
export interface CredentialStoreIssue {
  credential_id: string;
  name: string;
  store: "keepass" | "bitwarden" | "infisical";
  reason: string;
}

export interface CredentialRef {
  id: string;
  folder_id: string | null;
  name: string;
  kind: "password" | "key" | "agent" | "opkssh" | "vault" | "api_token" | "certificate";
  storage_mode: "managed" | "file_ref" | "external";
  hint: string;
  tags: string[];
  config: Record<string, unknown>;
  public_key: string | null;
  vault_key: string | null;
  default_username: string | null;
  last_rotated_at: number | null;
  expires_at: number | null;
  rotation_reminder_days: number | null;
  retain_history: boolean;
  icon_image_id: string | null;
  icon_name: string | null;
  icon_color: string | null;
  created_at: number;
  updated_at: number;
}

export interface CredentialHistoryEntry {
  id: string;
  credential_id: string;
  changed_at: number;
  note: string;
  rotated_by: string;
  has_value: boolean;
}

export interface CredentialSecretHistoryEntry {
  id: string;
  credential_id: string;
  rotated_at: number;
  vault_account: string;
  note: string;
  rotated_by: string;
}

export interface UsageRef {
  kind: "folder" | "connection" | "network_profile" | "infisical" | "sync";
  id: string;
  name: string;
  hostname?: string;
  // What the credential is for when it is not the login itself
  // ("API token", "client cert", "setup key", ...).
  role?: string;
  // Kept for an inventory host that is not in its folder now.
  unlisted?: boolean;
}

export interface AuditEvent {
  id: number;
  ts: number;
  action: string;
  target: string;
  metadata: Record<string, string>;
}

export interface AuditCount {
  key: string;
  count: number;
}

export interface AuditHostStat {
  host: string;
  name: string;
  connects: number;
  seconds: number;
  /** Connects with no matching disconnect: still open, or the app died. */
  unpaired: number;
  lastTs: number;
}

export interface AuditStats {
  since: number;
  until: number;
  total: number;
  firstTs: number;
  actions: AuditCount[];
  hosts: AuditHostStat[];
  /** key = YYYY-MM-DD in local time. */
  daily: AuditCount[];
  /** 24 buckets, local time. */
  hourly: number[];
  failures: AuditCount[];
  /** LLM approval gates: denied / yolo / auto / approved, in risk order. */
  gates: AuditCount[];
  llmActions: number;
  /** True when LLM logging was switched off inside the window, making the gate counts a floor. */
  llmLoggingOff: boolean;
  llmLoggingOffTs: number;
  connects: number;
  sessionSecs: number;
  unpaired: number;
  longestSecs: number;
}

export interface VaultStatus {
  state: "not_initialized" | "locked" | "unlocked";
  auto_unlock_available?: boolean;
  // How strongly the auto-unlock sidecar is bound to this machine. "weak" =
  // the v1 format whose key derivation can fall back to the hostname (macOS,
  // or a container with no /etc/machine-id); the UI warns on it. Absent when
  // there is no sidecar.
  sidecar_strength?: "strong" | "weak" | "none";
}

export interface GenerateKeyParams {
  key_type: "ed25519" | "rsa" | "ecdsa";
  bits?: number;
  comment: string;
  passphrase?: string;
}

// Optional folder placement shared by every credential kind.
interface CommonCreateExtras {
  folder_id?: string;
  // Unix timestamp when the secret expires (nil = no expiry). Honoured
  // for the user-set secret kinds (api_token, password, key); agent /
  // opkssh ignore it (they have no user-set expiry).
  expires_at?: number;
}

export type CredentialCreateInput =
  | ({
      kind: "password";
      name: string;
      password: string;
      hint?: string;
      tags?: string[];
      default_username?: string;
      rotation_reminder_days?: number;
    } & CommonCreateExtras)
  | ({
      kind: "key_generate";
      name: string;
      params: GenerateKeyParams;
      hint?: string;
      tags?: string[];
      default_username?: string;
    } & CommonCreateExtras)
  | ({
      kind: "key_import_paste";
      name: string;
      private_openssh: string;
      passphrase?: string;
      hint?: string;
      tags?: string[];
      default_username?: string;
    } & CommonCreateExtras)
  | ({
      kind: "key_file_ref";
      name: string;
      key_path: string;
      passphrase?: string;
      hint?: string;
      tags?: string[];
      default_username?: string;
    } & CommonCreateExtras)
  | ({
      kind: "agent";
      name: string;
      socket_path?: string;
      fingerprint?: string;
      hint?: string;
      tags?: string[];
      default_username?: string;
    } & CommonCreateExtras)
  | ({
      kind: "opkssh";
      name: string;
      key_basename: string;
      config_path?: string;
      provider_hint?: string;
      max_cert_age_hours?: number;
      max_cert_age_seconds?: number;
      hint?: string;
      tags?: string[];
      default_username?: string;
    } & CommonCreateExtras)
  | ({
      kind: "api_token";
      name: string;
      api_token_id: string;
      api_token_secret: string;
      hint?: string;
      tags?: string[];
    } & CommonCreateExtras)
  | ({
      kind: "certificate";
      name: string;
      /** base64 of the .p12 / .pfx / .pem file */
      cert_data: string;
      /** base64 of a separate key file (PEM), "" when the key is in cert_data */
      cert_key_data?: string;
      cert_password?: string;
      hint?: string;
      tags?: string[];
    } & CommonCreateExtras)
  | ({
      kind: "keepass";
      name: string;
      keepass_db_id: string;
      keepass_entry_uuid: string;
      keepass_field: string;
      keepass_is_key?: boolean;
      hint?: string;
      tags?: string[];
      default_username?: string;
    } & CommonCreateExtras)
  | ({
      kind: "bitwarden";
      name: string;
      bitwarden_server_id: string;
      bitwarden_cipher_id: string;
      bitwarden_field: string;
      bitwarden_is_key?: boolean;
      hint?: string;
      tags?: string[];
      default_username?: string;
    } & CommonCreateExtras)
  | ({
      kind: "infisical";
      name: string;
      infisical_server_id: string;
      infisical_project_id: string;
      infisical_environment: string;
      infisical_secret_path?: string;
      infisical_key: string;
      infisical_is_key?: boolean;
      hint?: string;
      tags?: string[];
      default_username?: string;
    } & CommonCreateExtras);

export interface CredentialCreateResult {
  credential?: CredentialRef;
  public_key?: string;
  fingerprint?: string;
}

export type OpksshCertLifetime = {
  credential_id: string;
  name: string;
  start: number; // unix seconds
  end: number;   // unix seconds: the next forced browser sign-in
};

// ----- Shared connection catalogs (app_catalog.go) -----

export type CatalogState = "ok" | "syncing" | "no_login" | "signed_out" | "error" | "locked" | "signing_in" | "waiting" | "waiting_vpn";

export interface CatalogInfo {
  // The catalog's own icon (its root folder's image), absent for none.
  icon_image_id?: string;
  id: string;
  name: string;
  base_url: string;
  server_name: string;
  account_name: string;
  root_folder_id: string;
  last_sync_at: number | null;
  last_error: string;
  sync_interval_sec: number;
  state: CatalogState;
  error?: string;
  slots: number;
  unbound: number;
  removed: number;
  // The network profile the catalog's traffic goes through, "" for direct.
  network_profile_id: string;
  // Who to ask for access (access_help, revision 27); absent for none.
  access_help?: string;
  // The team's external-secret servers (vault_servers, revision 30):
  // backend -> https address; a hint, never contacted on its own.
  vault_servers?: Record<string, string>;
  // The server can rename this device (revision 31).
  device_rename?: boolean;
}

// What an ssh-tool://catalog/open link resolved to (catalog PROTOCOL 8.3).
export interface CatalogOpenResult {
  status: "ok" | "not_connected" | "not_found";
  catalog_id?: string;
  catalog_name?: string;
  kind?: "folder" | "connection" | "slot";
  id?: string;
  connect_url?: string;
  sync_error?: string;
}

export interface CatalogPublishTarget { uuid: string; name: string; path: string }
export interface CatalogPublishTargets { targets: CatalogPublishTarget[]; can_create_space: boolean }
export interface CatalogPublishInput {
  catalog_id: string;
  folder_id: string;
  // One connection instead of the folder (catalog servers from revision 3).
  conn_id?: string;
  target_uuid: string;
  slot_names: Record<string, string>;
  // "What to send" categories left unticked.
  unsent: string[];
  // Usernames not to send while "User names" is ticked.
  skip_users?: string[];
  // Outside bastions (connection or inventory ids) not to send.
  jump_skip?: string[];
  no_shared_creds?: boolean;
  skip_creds?: string[];
  review_hash?: string;
  // Catalog-level slots (admin, revision 12): new slots for the whole
  // catalog; slot keys of other spaces not to move there and reuse.
  slots_at_catalog?: boolean;
  no_slot_move?: string[];
}
export interface PublishPlanRecord { kind: "folders" | "connections" | "forwards"; uuid: string; local_id: string; name: string; path: string; copy_of?: string }
export interface PublishPlanSlot {
  key: string; uuid: string; type: "cred" | "net" | "jump"; name: string; new: boolean;
  kind?: string; backend?: string; bind_target: string; bind_name: string; reused_from?: string; used_by: number;
  /** An existing slot of another space the publish moves to the catalog level and reuses. */
  move_to_catalog?: boolean; rev?: number;
  /** A new slot made for the whole catalog. */
  catalog_level?: boolean;
}
export interface PublishFreeText { kind: string; uuid: string; name: string; field: string; value: string; folder_level: boolean; inherited_from?: string }
export interface PublishRefusal { kind: string; local_id: string; name: string; reason: string }
export interface PublishOutsideJump {
  dynamic?: boolean; connection_id: string; name: string; used_by: string[]; include: boolean }
export interface PublishPlan {
  records: PublishPlanRecord[];
  slots: PublishPlanSlot[];
  /** Catalog-level slots on offer (admin, catalog protocol revision 12). */
  catalog_slots?: boolean;
  free_text: PublishFreeText[];
  refusals: PublishRefusal[];
  outside_jumps: PublishOutsideJump[];
  /** Uploaded icons, one per distinct image; kept ones stay local, with why. */
  images: PublishPlanImage[];
  /** The usernames set in the subtree; own = the publisher's own login. */
  users?: { name: string; records: number; own?: boolean; sent: boolean }[];
  review_hash: string;
  /** Settings the target sets and the published folder does not (it inherits them after the publish). */
  target_inherits: string[];
  /** References not sent (local credentials, networks, inventory bastions, missing ones), with why. */
  kept_local: { kind: string; name: string; field: string; reason: string; cred?: string }[];
  root_uuid: string;
}
export interface PublishPlanImage { sha256: string; image_id: string; records: string[]; kept: boolean; reason?: string; later?: boolean }
export interface CatalogPublishProblem { kind: string; local_id: string; name: string; path: string; field: string; code: string; message: string }
export interface CatalogPublishResult {
  published: boolean;
  unknown: boolean;
  message: string;
  problems?: CatalogPublishProblem[];
  warnings?: CatalogPublishProblem[];
  refusals?: PublishRefusal[];
  images?: PublishPlanImage[];
  stale?: boolean;
}
/** What keeping a catalog local, or copying from it, did (store.LocaliseResult). */
export interface CatalogMatchChange { field: string; value: string; where: "slot" | "folder" | "connection" | "record" | "local" | "forward" | "reference" }
export interface CatalogMatchConn { id: string; name: string; path: string; hostname: string; username: string }
export interface CatalogMatchPair { local: CatalogMatchConn; catalog: CatalogMatchConn; changes: CatalogMatchChange[] | null }
export interface CatalogMatchPreview {
  pairs: CatalogMatchPair[] | null;
  ambiguous: { local: CatalogMatchConn; options: CatalogMatchConn[] }[] | null;
  duplicates: { local: CatalogMatchConn; catalog_conn_id: string }[] | null;
  unmatched: number;
  last_run: number;
  last_run_pairs: number;
}
export interface CatalogMatchResult { pairs: number; bindings: number; forwards: number; folder: string; passwords: number; passwords_skipped: number; folders_removed?: number }

export interface LocaliseResult {
  folders: number; connections: number; forwards: number; credentials: number;
  emptied: { kind: "folders" | "connections"; id: string; name: string; field: string; slot: string }[];
  root_id: string;
  outside_jumps?: string[];
  passwords_skipped?: number;
}
export interface CatalogEnrollPreview {
  base_url: string; normalised_url: string; server_name: string; user_name: string; user_email: string;
  expires_in: number; device_name: string; existing_id?: string; existing_name?: string; existing_account?: string;
}
export interface SeenApp { device: string; version: string; last_seen: number }

export interface CatalogSlotInfo {
  can_write?: boolean;
  folder_name?: string;
  /** "" for a catalog-level slot (catalog protocol revision 12). */
  folder_uuid?: string;
  catalog_id: string;
  uuid: string;
  type: "cred" | "net" | "jump";
  name: string;
  kind: string; // cred: "slot" | "external"
  backend: string;
  external_ref_json?: string;
  doc_md: string;
  state: "bound" | "external" | "unbound";
  target_id?: string;
  target_name?: string;
  target_gone?: boolean;
  used_by: number;
  skipped?: boolean;
  covered?: boolean;
  /** The item in its backend's web vault (catalog external_links, https only). */
  open_url?: string;
  /** Bound by this user while the catalog names a Bitwarden / Vaultwarden
   *  item for it: the user's own credential wins until they drop it. */
  overrides_external?: boolean;
  /** Bitwarden / Vaultwarden servers registered here (with overrides_external). */
  vault_servers?: number;
}

// An unbound slot a connect needs (CatalogUnboundFor), in connect order.
export interface CatalogPendingSlot {
  catalog_id: string;
  catalog_name: string;
  slot_uuid: string;
  name: string;
  type: "cred" | "net" | "jump";
  role: "jump" | "net" | "cred" | "otp";
  doc_md: string;
  folder_name: string;
  connections: number;
  /** An external slot's backend and its item in that backend's web vault. */
  backend?: string;
  open_url?: string;
}

export interface CatalogRecordInfo {
  catalog_id: string;
  catalog_name: string;
  remote_uuid: string;
  removed: boolean;
  skeleton: boolean;
  doc_md: string;
  updated_by: string;
  updated_at: string;
  /** The catalog's value translated to local ids, without the user's layer. */
  catalog: InheritableSettings;
  /** The user's local layer (fields set here override `catalog`). */
  layer: Record<string, unknown>;
  suggested_auto_start?: boolean;
  suggested_tunnel_autostart?: boolean;
  /** The credential slot the record's auth_ref names (own or from its catalog folders). */
  auth_slot?: string;
  /** Record mode: this user may change the record itself. */
  can_write: boolean;
  /** Read-only record: this user may suggest a change (writers decide). */
  can_suggest?: boolean;
  folder_name: string;
  rev: number;
  form?: CatalogEditForm;
  /** The catalog takes icon images: record mode offers the image library. */
  images?: boolean;
}

/** A catalog record as the editor edits it, in local terms. */
export interface CatalogEditForm {
  name: string; hostname: string; protocol: string; tags: string[]; notes: string;
  icon_name: string | null; icon_color: string | null; doc_md: string;
  /** The record's "sha256:<hex>", and the local image with those bytes (what the editor sets). */
  icon_image?: string | null; icon_image_id?: string;
  settings: InheritableSettings;
  kind: string; local_addr: string | null; local_port: number | null; remote_host: string | null; remote_port: number | null;
  auto_start: boolean; description: string;
  // A forward's shared bookmarks (catalog revision 6).
  bookmarks?: ProxyBookmark[];
}
export interface CatalogEditInput {
  kind: "folders" | "connections" | "forwards"; local_id: string; rev: number;
  loaded: CatalogEditForm; edited: CatalogEditForm;
  accept_rev: number; resolve: Record<string, string>; slot_names: Record<string, string>;
}
export interface CatalogFieldChange { field: string; base: string; mine: string; theirs: string; both: boolean }
export interface CatalogEditPlan {
  need_slots?: PublishPlanSlot[]; conflicts?: CatalogFieldChange[]; conflict_rev?: number; refusals?: string[]; changed: string[];
}
export interface CatalogSaveResult {
  saved: boolean; message?: string; plan?: CatalogEditPlan;
  field_errors?: { kind: string; uuid: string; code: string; path: string; message: string }[];
  warnings?: { kind: string; uuid: string; code: string; path: string; message: string }[];
  still_local?: string[];
}
// A suggested edit of a catalog record (PROTOCOL 6.6).
export interface CatalogSuggestion {
  id: string; kind: string; uuid: string; base_rev: number; patch: unknown; note: string;
  status: string; author: string; mine: boolean; created_at: string;
  decided_by?: string; decided_at?: string; decision_note?: string;
}
export interface CatalogSuggestResult {
  sent: boolean; message?: string; plan?: CatalogEditPlan;
  field_errors?: { kind: string; uuid: string; code: string; path: string; message: string }[];
  suggestion?: CatalogSuggestion;
}
// "Set it on the folder instead": what setting one field on the folder
// would do to the other connections there (CatalogFolderOffers).
export interface CatalogFolderOffer {
  field: string; folder_id: string; folder_name: string;
  gain: string[]; switch: string[]; clear: string[]; keep: string[]; self_own: boolean;
}
export interface CatalogFolderSaveResult {
  saved: boolean; message?: string; folder?: CatalogSaveResult; record?: CatalogSaveResult; left?: string[];
}
export interface CatalogCreateInput { catalog_id: string; kind: "folders" | "connections" | "forwards"; parent_id: string; form: Partial<CatalogEditForm> }
export interface CatalogSlotInput {
  catalog_id: string; folder_id?: string; uuid?: string; type: "cred" | "net" | "jump"; name: string;
  kind?: string; backend?: string; external_ref?: unknown; doc_md: string;
}

/** An inventory host that stands for an existing connection. local_id is
 *  the connection's id now ("" when it is gone). */
export interface DynamicEntryLink {
  folder_id: string;
  external_id: string;
  connection_id?: string;
  catalog_id?: string;
  remote_uuid?: string;
  name: string;
  linked_at: number;
  local_id: string;
  /** A pin listed with the links (no Unlink: Unpin applies). */
  pinned?: boolean;
}

/** An open session on a secret its credential no longer has. */
export interface CredentialSession { id: string; kind: "ssh" | "db" | "kafka" | "bastion" }

export interface SshConfigHost { name: string; address: string; user: string; port: number; jump: string; key: string }

export const api = {
  ping: (name: string) => G.Ping(name),
  setWindowTitle: (title: string) => G.SetWindowTitle(title),
  // The text the MCP bridge sends as its instructions (internal/mcpprompt).
  mcpSystemPrompt: () => G.McpSystemPrompt() as unknown as Promise<string>,

  foldersList: () => G.FoldersList() as unknown as Promise<Folder[]>,
  foldersGet: (id: string) => G.FoldersGet(id) as unknown as Promise<Folder>,
  foldersCreate: (input: {
    parentId?: string;
    name: string;
    sortOrder?: number;
    settings?: InheritableSettings;
  }) =>
    G.FoldersCreate({
      parent_id: input.parentId,
      name: input.name,
      sort_order: input.sortOrder ?? 0,
      settings: input.settings ?? ({} as InheritableSettings),
    } as any) as unknown as Promise<Folder>,
  foldersUpdate: (input: {
    id: string;
    parentId?: string;
    clearParent?: boolean;
    name?: string;
    sortOrder?: number;
    settings?: InheritableSettings;
  }) =>
    G.FoldersUpdate({
      id: input.id,
      parent_id: input.parentId,
      clear_parent: input.clearParent ?? false,
      name: input.name,
      sort_order: input.sortOrder,
      settings: input.settings,
    } as any),
  foldersDelete: (id: string) => G.FoldersDelete(id),

  connectionsList: (folderId?: string) =>
    G.ConnectionsList(folderId ?? null) as unknown as Promise<Connection[]>,
  connectionsGet: (id: string) =>
    G.ConnectionsGet(id) as unknown as Promise<Connection>,
  connectionsCreate: (input: {
    folderId?: string;
    name: string;
    hostname: string;
    sortOrder?: number;
    overrides?: InheritableSettings;
    tags?: string[];
    notes?: string;
    protocol?: string;
    localShellKind?: string | null;
    localShellDir?: string | null;
  }) =>
    nn(G.ConnectionsCreate({
      folder_id: input.folderId,
      name: input.name,
      hostname: input.hostname,
      sort_order: input.sortOrder ?? 0,
      overrides: input.overrides ?? ({} as InheritableSettings),
      tags: input.tags ?? [],
      notes: input.notes ?? "",
      protocol: input.protocol ?? "ssh",
      local_shell_kind: input.localShellKind ?? null,
      local_shell_dir: input.localShellDir ?? null,
    } as any)),
  connectionsUpdate: (input: {
    id: string;
    folderId?: string;
    clearFolder?: boolean;
    name?: string;
    hostname?: string;
    sortOrder?: number;
    overrides?: InheritableSettings;
    tags?: string[];
    notes?: string;
    favorite?: boolean;
    protocol?: string;
    localShellKind?: string | null;
    clearLocalShellKind?: boolean;
    localShellDir?: string | null;
    clearLocalShellDir?: boolean;
    openHidden?: boolean;
  }) =>
    G.ConnectionsUpdate({
      id: input.id,
      folder_id: input.folderId,
      clear_folder: input.clearFolder ?? false,
      name: input.name,
      hostname: input.hostname,
      sort_order: input.sortOrder,
      overrides: input.overrides,
      tags: input.tags,
      notes: input.notes,
      favorite: input.favorite,
      protocol: input.protocol,
      local_shell_kind: input.localShellKind,
      clear_local_shell_kind: input.clearLocalShellKind ?? false,
      local_shell_dir: input.localShellDir,
      clear_local_shell_dir: input.clearLocalShellDir ?? false,
      open_hidden: input.openHidden,
    } as any),
  connectionsDelete: (id: string) => G.ConnectionsDelete(id),
  connectionsClone: (id: string) => G.ConnectionsClone(id) as Promise<Connection | null>,
  connectionsRecent: () => G.ConnectionsRecent() as Promise<Connection[]>,
  connectionsRecentTimes: () =>
    G.ConnectionsRecentTimes() as unknown as Promise<Record<string, number> | null>,
  connectionsFavorites: () => G.ConnectionsFavorites() as Promise<Connection[]>,
  connectionsSetFavorite: (id: string, fav: boolean) => G.ConnectionsSetFavorite(id, fav),
  broadcastList: () => G.BroadcastList() as unknown as Promise<string[]>,
  broadcastAdd: (sessionId: string) => G.BroadcastAdd(sessionId),
  broadcastRemove: (sessionId: string) => G.BroadcastRemove(sessionId),
  broadcastClear: () => G.BroadcastClear(),
  broadcastSetAll: (ids: string[]) => G.BroadcastSetAll(ids),
  broadcastFanOut: (originId: string, b64: string, command: boolean) =>
    G.BroadcastFanOut(originId, b64, command) as unknown as Promise<string>,
  broadcastListGroups: () =>
    G.BroadcastListGroups() as unknown as Promise<Record<string, string[]>>,
  broadcastAddTo: (groupId: string, sessionId: string) =>
    G.BroadcastAddTo(groupId, sessionId),
  broadcastRemoveFrom: (groupId: string, sessionId: string) =>
    G.BroadcastRemoveFrom(groupId, sessionId),
  broadcastClearGroup: (groupId: string) => G.BroadcastClearGroup(groupId),
  broadcastGroupDelete: (groupId: string) => G.BroadcastGroupDelete(groupId),
  broadcastSetAllInGroup: (groupId: string, ids: string[]) =>
    G.BroadcastSetAllInGroup(groupId, ids),
  pathIsDir: (path: string) => G.PathIsDir(path) as unknown as Promise<boolean>,
  imagesUpload: (b64: string, mime: string) => G.ImagesUpload(b64, mime) as Promise<string>,
  imagesList: () => G.ImagesList() as unknown as Promise<Array<{ id: string; mime: string; use_count: number }>>,
  imagesDelete: (id: string) => G.ImagesDelete(id) as unknown as Promise<number>,
  imagesDeleteUnused: () => G.ImagesDeleteUnused() as unknown as Promise<number>,
  imagesSetFolder: (folderId: string, imageId: string) => G.ImagesSetFolder(folderId, imageId),
  imagesSetConnection: (connId: string, imageId: string) => G.ImagesSetConnection(connId, imageId),
  imagesSetCredential: (credId: string, imageId: string) => G.ImagesSetCredential(credId, imageId),
  imagesSetCredentialFolder: (folderId: string, imageId: string) => G.ImagesSetCredentialFolder(folderId, imageId),
  iconSetFolderNamed: (folderId: string, name: string, color: string) => G.IconSetFolderNamed(folderId, name, color),
  iconSetConnectionNamed: (connId: string, name: string, color: string) => G.IconSetConnectionNamed(connId, name, color),
  iconSetCredentialNamed: (credId: string, name: string, color: string) => G.IconSetCredentialNamed(credId, name, color),
  iconSetCredentialFolderNamed: (folderId: string, name: string, color: string) => G.IconSetCredentialFolderNamed(folderId, name, color),
  connectionsBatchUpdate: (input: {
    ids: string[];
    patch: InheritableSettings;
    clear_fields: string[];
    add_tags?: string[];
    remove_tags?: string[];
  }) =>
    G.ConnectionsBatchUpdate(input as any) as unknown as Promise<{ updated: number }>,
  connectionsTouch: (id: string) => G.ConnectionsTouch(id),
  connectionsResolve: (id: string) =>
    G.ConnectionsResolve(id) as unknown as Promise<ResolvedSettings>,

  credentialsList: () =>
    G.CredentialsList() as unknown as Promise<CredentialRef[]>,
  credentialsGet: (id: string) =>
    G.CredentialsGet(id) as unknown as Promise<CredentialRef>,
  credentialsCreate: (input: CredentialCreateInput) =>
    G.CredentialsCreate(input as any) as unknown as Promise<CredentialCreateResult>,
  credentialsUpdate: (input: {
    id: string;
    kind?: string;
    folder_id?: string;
    set_folder_to_null?: boolean;
    name?: string;
    hint?: string;
    tags?: string[];
    default_username?: string;
    set_default_username_to_null?: boolean;
    config?: Record<string, any>;
    set_public_key_to_null?: boolean;
    expires_at?: number;
    set_expires_at_to_null?: boolean;
  }) => G.CredentialsUpdate(input as any) as unknown as Promise<CredentialRef>,
  credentialsDelete: (id: string) => G.CredentialsDelete(id),
  credentialsRotatePassword: (id: string, newPassword: string) =>
    G.CredentialsRotatePassword(id, newPassword) as unknown as Promise<CredentialRef>,
  credentialsRevealSecret: (id: string) =>
    G.CredentialsRevealSecret(id) as unknown as Promise<string>,
  credentialsRotateKey: (input: {
    id: string;
    generate_new: boolean;
    private_openssh?: string;
    passphrase?: string;
  }) => G.CredentialsRotateKey(input as any) as unknown as Promise<CredentialRef>,
  /** data / key_data are base64; key_data "" when the key is inside data. */
  credentialsReplaceCertificate: (input: { id: string; data: string; key_data?: string; password?: string }) =>
    G.CredentialsReplaceCertificate(input as any) as unknown as Promise<CredentialRef>,
  credentialsRotateAPIToken: (input: {
    id: string;
    token_id?: string | null;   // null = leave unchanged
    new_secret?: string;        // "" = leave unchanged
  }) => G.CredentialsRotateAPIToken(input as any) as unknown as Promise<CredentialRef>,
  credentialsUsage: (id: string) =>
    G.CredentialsUsage(id) as unknown as Promise<UsageRef[]>,
  credentialsHistory: (id: string) =>
    G.CredentialsHistory(id) as unknown as Promise<CredentialHistoryEntry[]>,
  credentialsSecretHistory: (id: string) =>
    G.CredentialsSecretHistory(id) as unknown as Promise<CredentialSecretHistoryEntry[]>,
  credentialStoreIssues: () =>
    G.CredentialStoreIssues() as unknown as Promise<CredentialStoreIssue[]>,
  credentialsTotpCode: (id: string) =>
    G.CredentialsTotpCode(id) as unknown as Promise<{ code: string; remaining: number }>,
  credentialsRevealSecretHistory: (historyId: string) =>
    G.CredentialsRevealSecretHistory(historyId) as unknown as Promise<string>,
  credentialsDeleteSecretHistory: (historyId: string) =>
    G.CredentialsDeleteSecretHistory(historyId),

  credentialFoldersList: () =>
    G.CredentialFoldersList() as unknown as Promise<CredentialFolder[]>,
  credentialFoldersCreate: (name: string, parentId?: string) =>
    G.CredentialFoldersCreate(name, parentId ?? null) as unknown as Promise<CredentialFolder>,
  credentialFoldersUpdate: (id: string, name?: string, parentId?: string, clearParent?: boolean) =>
    G.CredentialFoldersUpdate(id, name ?? null, parentId ?? null, clearParent ?? false) as unknown as Promise<CredentialFolder>,
  credentialFoldersDelete: (id: string) => G.CredentialFoldersDelete(id),

  vaultStatus: () => G.VaultStatus() as unknown as Promise<VaultStatus>,
  vaultInit: (passphrase: string, rememberOnMachine: boolean) =>
    G.VaultInit(passphrase, rememberOnMachine),
  vaultUnlock: (passphrase: string, rememberOnMachine: boolean) =>
    G.VaultUnlock(passphrase, rememberOnMachine),
  vaultAutoUnlock: () => G.VaultAutoUnlock(),
  vaultLock: (forgetSidecar: boolean) => G.VaultLock(forgetSidecar),
  vaultChangePassphrase: (oldPassphrase: string, newPassphrase: string) =>
    G.VaultChangePassphrase(oldPassphrase, newPassphrase),

  auditList: (action: string, limit: number, before: number) =>
    G.AuditList({ action, limit, before }) as unknown as Promise<AuditEvent[]>,
  auditPurge: (olderThanDays: number) => G.AuditPurge(olderThanDays) as unknown as Promise<number>,
  auditStats: (windowDays: number) => nn(G.AuditStats(windowDays)) as Promise<AuditStats>,

  backupsCreate: (passphrase: string, destPath?: string) =>
    nn(G.BackupsCreate({ passphrase, dest_path: destPath ?? "" })) as Promise<BackupCreateResult>,
  backupsList: () => G.BackupsList() as unknown as Promise<BackupInfo[]>,
  // currentPassphrase: when the backup has another one than the vault now
  // ("current passphrase needed").
  // Empty = not known: the safety copy gets the backup's passphrase.
  backupsRestore: (srcPath: string, passphrase: string, currentPassphrase?: string) =>
    G.BackupsRestore({
      src_path: srcPath, passphrase,
      current_passphrase: currentPassphrase ?? "",
      current_unknown: currentPassphrase === "",
    }),
  backupsDelete: (path: string) => G.BackupsDelete(path),
  autoBackupPrefsGet: () => G.AutoBackupPrefsGet() as unknown as Promise<AutoBackupPrefs>,
  autoBackupPrefsSet: (prefs: AutoBackupPrefs) => G.AutoBackupPrefsSet(prefs),

  sshConnect: (connectionId: string) => nn(G.SshConnect(connectionId)).then(recordVia),
  // Open another session against what an existing session is connected to
  // (Reconnect button, pane split). Accepts both a saved connection id and
  // the synthetic "dyn:<entryId>" a dynamic-inventory session carries -
  // sshConnect only understands the former.
  sshReopen: (connectionId: string) => nn(G.SshReopen(connectionId)).then(recordVia),
  // Rejects when the connection (saved or "dyn:<entry>") is disabled or
  // does not resolve: Reconnect asks before it tears the session down.
  connectionCheckEnabled: (connectionId: string) =>
    G.ConnectionCheckEnabled(connectionId) as unknown as Promise<void>,
  // overrideCredentialId: empty string falls through to SshConnect
  // behaviour (use the connection's persisted auth_ref). Non-empty
  // forces this credential for the target hop on this one attempt
  // only - the persisted auth_ref is left untouched.
  sshConnectWithOverride: (connectionId: string, overrideCredentialId: string) =>
    nn(G.SshConnectWithOverride(connectionId, overrideCredentialId)).then(recordVia),
  sshConnectAdvanced: (connectionId: string, overrideCredentialId: string, overrideUsername: string, overridePassword: string) =>
    nn(G.SshConnectAdvanced(connectionId, overrideCredentialId, overrideUsername, overridePassword)).then(recordVia),
  // One-shot server health probe (load / memory / disk / users) for the
  // focused session's host. ok=false means the host answered but nothing
  // parsed (network gear, non-Linux); rejects if the session is gone.
  importKeyForConnections: (path: string, passphrase: string | null, connectionIds: string[]) =>
    G.ImportKeyForConnections(path, passphrase, connectionIds) as unknown as Promise<number>,
  sshServerStats: (sessionId: string) =>
    G.SshServerStats(sessionId) as unknown as Promise<ServerStats | null>,
  // The same snapshot for a local shell's own machine (the distro for WSL).
  localHostStats: (sessionId: string) =>
    G.LocalHostStats(sessionId) as unknown as Promise<ServerStats | null>,
  // System status tabs: top processes, systemd services, and the two
  // actions on them. sshSystemAction rejects with a "sudo-password-required: "
  // message when root is needed and no password is known.
  sshTopProcesses: (sessionId: string, by: "cpu" | "mem", limit: number) =>
    G.SshTopProcesses(sessionId, by, limit) as unknown as Promise<ProcInfo[] | null>,
  sshServices: (sessionId: string, state: "failed" | "running" | "all") =>
    G.SshServices(sessionId, state) as unknown as Promise<UnitInfo[] | null>,
  sshUnitLog: (sessionId: string, unit: string) =>
    G.SshUnitLog(sessionId, unit) as unknown as Promise<string[] | null>,
  // The read-only half for a local shell (WSL, or a Linux machine);
  // localSysinfo says whether the shell supports it at all.
  localSysinfo: (sessionId: string) => G.LocalSysinfo(sessionId) as unknown as Promise<boolean>,
  localTopProcesses: (sessionId: string, by: "cpu" | "mem", limit: number) =>
    G.LocalTopProcesses(sessionId, by, limit) as unknown as Promise<ProcInfo[] | null>,
  localServices: (sessionId: string, state: "failed" | "running" | "all") =>
    G.LocalServices(sessionId, state) as unknown as Promise<UnitInfo[] | null>,
  localUnitLog: (sessionId: string, unit: string) =>
    G.LocalUnitLog(sessionId, unit) as unknown as Promise<string[] | null>,
  sshSystemAction: (sessionId: string, kind: "signal" | "service", pid: number, unit: string, verb: string, password: string) =>
    G.SshSystemAction(sessionId, kind, pid, unit, verb, password) as unknown as Promise<void>,
  // Fleet tools: read-only facts, TLS certificates, one file across hosts,
  // and the append-only public key copy. All take connection ids (and
  // "dyn:<entryId>" dynamic entries) and run 8 hosts at a time.
  gatherFacts: (input: { connection_ids: string[]; facts: string[]; custom: string; timeout_seconds: number }) =>
    G.GatherFacts(input as any) as unknown as Promise<FactsHostResult[]>,
  // The fact catalog, presets and report defaults (one source, in Go), and
  // a folder's stored runs.
  factsCatalog: () => G.FactsCatalog() as unknown as Promise<FactsCatalog>,
  factsLatest: () =>
    G.FactsLatest() as unknown as Promise<Record<string, FactsRunStored> | null>,
  factsHistory: (folderId: string) =>
    G.FactsHistory(folderId) as unknown as Promise<FactsRunStored[] | null>,
  factsSaveRun: (folderId: string, run: FactsRunStored) =>
    G.FactsSaveRun(folderId, run as any) as unknown as Promise<void>,
  factsDeleteRun: (folderId: string, at: number) =>
    G.FactsDeleteRun(folderId, at) as unknown as Promise<void>,
  factsReportSettingsGet: (folderId: string) =>
    G.FactsReportSettingsGet(folderId) as unknown as Promise<ReportSettingsWire>,
  factsReportSettingsSet: (folderId: string, rs: ReportSettingsWire) =>
    G.FactsReportSettingsSet(folderId, rs as any) as unknown as Promise<void>,
  mcpFactsApprovalRespond: (approvalId: string, approve: boolean, hostIds: string[]) =>
    G.McpFactsApprovalRespond(approvalId, approve, hostIds) as unknown as Promise<void>,
  checkTLSCerts: (input: { connection_ids: string[]; ports: number[] }) =>
    G.CheckTLSCerts(input as any) as unknown as Promise<TLSCertResult[]>,
  readFileAcross: (ids: string[], path: string) =>
    G.ReadFileAcross(ids, path) as unknown as Promise<FileReadResult[]>,
  copySSHKey: (ids: string[], credentialId: string, comment: string, apply: boolean, allowRoot: boolean) =>
    G.CopySSHKey(ids, credentialId, comment, apply, allowRoot) as unknown as Promise<CopyKeyResult[]>,
  // Upload one file or directory to many hosts. Subscribe to
  // "fleet_upload:<runId>" first; sftpCancelTransfer(runId) stops it.
  fleetUploadStart: (runId: string, ids: string[], options: FleetUploadOptions, labels?: Record<string, string>) =>
    G.FleetUploadStart(runId, { ids, options, labels } as any) as Promise<void>,
  // Download from many: scan first (files + bytes per host, nothing
  // fetched), then start; events on "fleet_download:<runId>".
  fleetDownloadScan: (ids: string[], options: FleetDownloadOptions, labels?: Record<string, string>) =>
    G.FleetDownloadScan({ ids, options, labels } as any) as unknown as Promise<FleetTransferHost[]>,
  fleetDownloadStart: (runId: string, ids: string[], options: FleetDownloadOptions, labels?: Record<string, string>) =>
    G.FleetDownloadStart(runId, { ids, options, labels } as any) as Promise<void>,
  fleetOpenDir: (dir: string) => G.FleetOpenDir(dir) as Promise<void>,
  // Largest directories on one filesystem (du -x, two levels). Slow on big
  // trees, so only ever on an explicit click; the host caps it at 20s.
  sshDiskTopDirs: (sessionId: string, mount: string) =>
    G.SshDiskTopDirs(sessionId, mount) as unknown as Promise<DiskTopResult>,
  // Abort an in-flight connect (e.g. hung on opkssh OIDC login) by its
  // connection id. No-op if nothing is connecting for that id.
  sshCancelConnect: (connectionId: string) =>
    G.SshCancelConnect(connectionId) as unknown as Promise<boolean>,
  sshGetConnectDebug: (connectionId: string) =>
    G.SshGetConnectDebug(connectionId) as unknown as Promise<string[]>,
  appGetLogs: () => G.AppGetLogs() as unknown as Promise<string[]>,
  appClearLogs: () => G.AppClearLogs(),
  frontendLog: (line: string) => G.FrontendLog(line),
  appGetLogTailEnabled: () => G.AppGetLogTailEnabled() as unknown as Promise<boolean>,
  appSetLogTailEnabled: (on: boolean) => G.AppSetLogTailEnabled(on),
  setConnectionPassword: (connectionId: string, password: string) =>
    G.SetConnectionPassword(connectionId, password),
  clearConnectionPassword: (connectionId: string) =>
    G.ClearConnectionPassword(connectionId),
  getConnectionHasPassword: (connectionId: string) =>
    G.GetConnectionHasPassword(connectionId) as unknown as Promise<boolean>,
  sshWrite: (sessionId: string, dataB64: string) => G.SshWrite(sessionId, dataB64),
  sshWriteCommand: (sessionId: string, dataB64: string) => G.SshWriteCommand(sessionId, dataB64),
  sshGetScrollback: (sessionId: string) =>
    G.SshGetScrollback(sessionId) as unknown as Promise<{ b64: string; cum: number; lines?: number; marks?: CommandMark[] | null; ended?: { reason?: string } }>,
  sessionSensitive: (sessionId: string) => G.SessionSensitive(sessionId) as unknown as Promise<boolean>,
  sshEndedState: (sessionId: string) =>
    G.SshEndedState(sessionId) as unknown as Promise<{ state: string; reason?: string; clean?: boolean; next?: string } | null>,
  sshResize: (sessionId: string, cols: number, rows: number) =>
    G.SshResize(sessionId, cols, rows),
  sshDisconnect: (sessionId: string) => G.SshDisconnect(sessionId),
  sshCancelReconnect: (oldSessionId: string) => G.SshCancelReconnect(oldSessionId),
  sshSystemCommand: (connectionId: string) =>
    G.SshSystemCommand(connectionId) as unknown as Promise<string>,
  sshLaunchInSystemTerminal: (connectionId: string) =>
    G.SshLaunchInSystemTerminal(connectionId),
  openURL: (url: string) => G.OpenURL(url),
  logDir: () => G.LogDir() as unknown as Promise<string>,
  appVersion: () => G.AppVersion() as unknown as Promise<AppVersionInfo>,
  appAbout: () => G.AppAbout() as unknown as Promise<AboutInfo>,
  aboutOpenDir: (which: "data" | "logs") => G.AboutOpenDir(which) as unknown as Promise<void>,
  profileStats: () => G.ProfileStats() as unknown as Promise<ProfileStats>,

  keepassList: () =>
    G.KeepassList() as unknown as Promise<KeepassDatabaseInfo[]>,
  keepassSave: (input: KeepassSaveInput) =>
    G.KeepassSave(input as unknown as Parameters<typeof G.KeepassSave>[0]) as unknown as Promise<KeepassDatabaseInfo>,
  keepassDelete: (id: string) => G.KeepassDelete(id),
  keepassRefresh: (id: string) => G.KeepassRefresh(id) as unknown as Promise<string>,
  keepassBrowse: (id: string) =>
    G.KeepassBrowse(id) as unknown as Promise<KeepassGroupInfo[]>,
  keepassPickFile: () => G.KeepassPickFile() as unknown as Promise<string>,
  keepassEnsureCredential: (input: {
    db_id: string;
    entry_uuid: string;
    field: string;
    is_key: boolean;
    name: string;
    username?: string;
    folder_id?: string | null;
  }) =>
    G.KeepassEnsureCredential(input as unknown as Parameters<typeof G.KeepassEnsureCredential>[0]) as unknown as Promise<CredentialRef>,

  // Shared connection catalogs.
  catalogList: () => G.CatalogList() as unknown as Promise<CatalogInfo[]>,
  catalogAdd: (baseURL: string, networkProfileId = "") => G.CatalogAdd(baseURL, networkProfileId) as unknown as Promise<CatalogInfo>,
  catalogSetNetwork: (id: string, networkProfileId: string) => G.CatalogSetNetwork(id, networkProfileId) as Promise<void>,
  catalogOpenLink: (url: string, kind: string, uuid: string) => G.CatalogOpenLink(url, kind, uuid) as unknown as Promise<CatalogOpenResult>,
  catalogSignIn: (id: string) => G.CatalogSignIn(id) as unknown as Promise<void>,
  catalogCancelSignIn: (id: string) => G.CatalogCancelSignIn(id) as unknown as Promise<void>,
  catalogSignOut: (id: string) => G.CatalogSignOut(id) as unknown as Promise<void>,
  catalogRemove: (id: string) => G.CatalogRemove(id) as unknown as Promise<void>,
  catalogDuplicate: (id: string, name: string, hostname: string) =>
    G.CatalogDuplicate(id, name, hostname) as unknown as Promise<{ id: string; warning?: string }>,
  dynamicEntrySaveAsConnection: (dynId: string, folderId: string, repoint: boolean) =>
    G.DynamicEntrySaveAsConnection(dynId, folderId, repoint) as unknown as Promise<{ connection_id: string; repointed: number }>,
  catalogMatchPreview: (id: string, picks: Record<string, string>) =>
    G.CatalogMatchPreview(id, picks) as unknown as Promise<CatalogMatchPreview>,
  catalogMatchApply: (id: string, pairs: Record<string, string>, removeEmpty: boolean) =>
    G.CatalogMatchApply(id, pairs, removeEmpty) as unknown as Promise<CatalogMatchResult>,
  catalogMatchUndo: (id: string) => G.CatalogMatchUndo(id) as unknown as Promise<{ pairs: number; kept: number }>,
  catalogRemoveKeepLocal: (id: string) => G.CatalogRemoveKeepLocal(id) as unknown as Promise<LocaliseResult>,
  catalogCopyToLocal: (kind: "folders" | "connections", id: string, targetFolderId: string) =>
    G.CatalogCopyToLocal(kind, id, targetFolderId) as unknown as Promise<LocaliseResult>,
  catalogSetConfig: (id: string, name: string, intervalSec: number) =>
    G.CatalogSetConfig(id, name, intervalSec) as unknown as Promise<void>,
  catalogSyncNow: (id: string) => G.CatalogSyncNow(id) as unknown as Promise<void>,
  catalogRecordSave: (inp: CatalogEditInput) => G.CatalogRecordSave(inp as any) as unknown as Promise<CatalogSaveResult>,
  catalogSuggest: (inp: CatalogEditInput, note: string) => G.CatalogSuggest(inp as any, note) as unknown as Promise<CatalogSuggestResult>,
  catalogSuggestions: (kind: "folders" | "connections", id: string) =>
    G.CatalogSuggestions(kind, id) as unknown as Promise<CatalogSuggestion[] | null>,
  catalogSuggestionWithdraw: (kind: "folders" | "connections", id: string, suggestionId: string) =>
    G.CatalogSuggestionWithdraw(kind, id, suggestionId) as unknown as Promise<void>,
  catalogFolderOffers: (inp: CatalogEditInput) => G.CatalogFolderOffers(inp as any) as unknown as Promise<CatalogFolderOffer[]>,
  catalogRecordSaveOnFolder: (inp: CatalogEditInput, fields: string[]) =>
    G.CatalogRecordSaveOnFolder(inp as any, fields) as unknown as Promise<CatalogFolderSaveResult>,
  catalogCreate: (inp: CatalogCreateInput) => G.CatalogCreate(inp as any) as unknown as Promise<string>,
  catalogMove: (kind: "folders" | "connections" | "forwards", id: string, parentId: string) => G.CatalogMove(kind, id, parentId) as unknown as Promise<void>,
  catalogDelete: (kind: "folders" | "connections" | "forwards", id: string, recursive: boolean) => G.CatalogDelete(kind, id, recursive) as unknown as Promise<void>,
  catalogSlotCreate: (inp: CatalogSlotInput) => G.CatalogSlotCreate(inp as any) as unknown as Promise<void>,
  catalogSlotUpdate: (inp: CatalogSlotInput) => G.CatalogSlotUpdate(inp as any) as unknown as Promise<void>,
  catalogSlotDelete: (catalogId: string, uuid: string) => G.CatalogSlotDelete(catalogId, uuid) as unknown as Promise<void>,
  catalogPublishTargets: (id: string) => G.CatalogPublishTargets(id) as unknown as Promise<CatalogPublishTargets>,
  catalogPublishPreview: (inp: CatalogPublishInput) => G.CatalogPublishPreview(inp as any) as unknown as Promise<PublishPlan>,
  catalogPublish: (inp: CatalogPublishInput) => G.CatalogPublish(inp as any) as unknown as Promise<CatalogPublishResult>,
  catalogEnrollInspect: (url: string, code: string, networkProfileId = "") => G.CatalogEnrollInspect(url, code, networkProfileId) as unknown as Promise<CatalogEnrollPreview>,
  catalogEnrollConfirm: (url: string, code: string, replace: boolean, networkProfileId = "") => G.CatalogEnrollConfirm(url, code, replace, networkProfileId) as unknown as Promise<CatalogInfo>,
  catalogPublishOldApps: () => G.CatalogPublishOldApps() as unknown as Promise<SeenApp[]>,
  catalogResetRecordField: (kind: "folders" | "connections", id: string, field: string) =>
    G.CatalogResetRecordField(kind, id, field) as unknown as Promise<void>,
  catalogSlots: (id: string) => G.CatalogSlots(id) as unknown as Promise<CatalogSlotInfo[]>,
  catalogBind: (id: string, slot: string, target: string) => G.CatalogBind(id, slot, target) as unknown as Promise<void>,
  catalogUnbind: (id: string, slot: string) => G.CatalogUnbind(id, slot) as unknown as Promise<void>,
  catalogUseExternal: (id: string, slot: string) => G.CatalogUseExternal(id, slot) as unknown as Promise<void>,
  catalogUnboundFor: (ids: string[], purpose: string) => G.CatalogUnboundFor(ids, purpose) as unknown as Promise<CatalogPendingSlot[]>,
  catalogSkipOTP: (id: string, slot: string) => G.CatalogSkipOTP(id, slot) as unknown as Promise<void>,
  catalogRecord: (kind: "folders" | "connections" | "forwards", id: string) =>
    G.CatalogRecord(kind, id) as unknown as Promise<CatalogRecordInfo>,
  catalogSetLayer: (kind: "folders" | "connections" | "forwards", id: string, layerJSON: string) =>
    G.CatalogSetLayer(kind, id, layerJSON) as unknown as Promise<void>,
  catalogKeepLocal: (kind: "folders" | "connections", id: string) =>
    G.CatalogKeepLocal(kind, id) as unknown as Promise<void>,
  catalogDeleteRemoved: (kind: "folders" | "connections", id: string) =>
    G.CatalogDeleteRemoved(kind, id) as unknown as Promise<void>,
  forwardsSetDisabled: (id: string, disabled: boolean) =>
    G.ForwardsSetDisabled(id, disabled) as unknown as Promise<void>,
  bitwardenList: () =>
    G.BitwardenList() as unknown as Promise<BitwardenServerInfo[]>,
  bitwardenSave: (input: BitwardenSaveInput) =>
    G.BitwardenSave(input as unknown as Parameters<typeof G.BitwardenSave>[0]) as unknown as Promise<BitwardenServerInfo>,
  bitwardenDelete: (id: string) => G.BitwardenDelete(id),
  bitwardenSync: (id: string) => G.BitwardenSync(id) as unknown as Promise<string>,
  bitwardenBrowse: (id: string) =>
    G.BitwardenBrowse(id) as unknown as Promise<BitwardenGroupInfo[]>,
  bitwardenEnsureCredential: (input: {
    server_id: string;
    cipher_id: string;
    field: string;
    is_key: boolean;
    name: string;
    username?: string;
    folder_id?: string | null;
  }) =>
    G.BitwardenEnsureCredential(input as unknown as Parameters<typeof G.BitwardenEnsureCredential>[0]) as unknown as Promise<CredentialRef>,

  infisicalList: () =>
    G.InfisicalList() as unknown as Promise<InfisicalServerInfo[]>,
  infisicalSave: (input: InfisicalSaveInput) =>
    G.InfisicalSave(input as unknown as Parameters<typeof G.InfisicalSave>[0]) as unknown as Promise<InfisicalServerInfo>,
  infisicalDelete: (id: string) => G.InfisicalDelete(id),
  infisicalTestLogin: (id: string) => G.InfisicalTestLogin(id),
  infisicalBrowse: (id: string) =>
    G.InfisicalBrowse(id) as unknown as Promise<InfisicalGroupInfo[]>,
  infisicalEnsureCredential: (input: {
    server_id: string;
    project_id: string;
    environment: string;
    secret_path: string;
    key: string;
    is_key: boolean;
    name: string;
    username?: string;
    folder_id?: string | null;
  }) =>
    G.InfisicalEnsureCredential(input as unknown as Parameters<typeof G.InfisicalEnsureCredential>[0]) as unknown as Promise<CredentialRef>,

  networkProfilesList: () =>
    G.NetworkProfilesList() as unknown as Promise<NetworkProfileInfo[]>,
  networkProfileCreate: (name: string, confText: string) =>
    G.NetworkProfileCreate(name, confText) as unknown as Promise<NetworkProfileInfo>,
  networkProfileUpdate: (id: string, name: string, confText: string) =>
    G.NetworkProfileUpdate(id, name, confText) as unknown as Promise<NetworkProfileInfo>,
  networkProfileDelete: (id: string) => G.NetworkProfileDelete(id),
  networkProfileRenderConf: (id: string) =>
    G.NetworkProfileRenderConf(id) as unknown as Promise<string>,
  networkProfileStop: (id: string) => G.NetworkProfileStop(id),
  /** Sign this computer in again while the tunnel stays up; waits for the browser. */
  networkProfileRenewSignIn: (id: string) =>
    G.NetworkProfileRenewSignIn(id) as unknown as Promise<NetworkProfileInfo>,
  /** Stop the tunnel and take this computer off the VPN's network. */
  networkProfileSignOut: (id: string) => G.NetworkProfileSignOut(id),
  /** Names of what goes through the running tunnel now. */
  networkProfileUsers: (id: string) => G.NetworkProfileUsers(id) as unknown as Promise<string[]>,
  /** Open ports of the browsers started on a VPN profile. */
  browserProxiesList: () => G.BrowserProxiesList() as unknown as Promise<BrowserProxy[] | null>,
  browserProxyClose: (profileId: string) => G.BrowserProxyClose(profileId),
  openTogether: (token: string, ids: string[]) => G.OpenTogether(token, ids) as unknown as Promise<void>,
  openTogetherDone: (token: string) => G.OpenTogetherDone(token) as unknown as Promise<void>,
  networkProfileSetOnDemand: (id: string, what: string) =>
    G.NetworkProfileSetOnDemand(id, what) as unknown as Promise<NetworkProfileInfo>,
  networkProfileSetPolicy: (id: string, mode: string, paused: boolean) =>
    G.NetworkProfileSetPolicy(id, mode, paused) as unknown as Promise<NetworkProfileInfo>,
  networkProfileSetIdleStop: (id: string, minutes: number | null) =>
    G.NetworkProfileSetIdleStop(id, minutes as any) as unknown as Promise<NetworkProfileInfo>,
  networkProfileTest: (id: string) =>
    G.NetworkProfileTest(id) as unknown as Promise<WgStatus>,
  networkProfileCreateNetbird: (name: string, managementURL: string, deviceName: string, setupKeyCredentialId: string, login: string) =>
    G.NetworkProfileCreateNetbird(name, managementURL, deviceName, setupKeyCredentialId, login) as unknown as Promise<NetworkProfileInfo>,
  networkProfileUpdateNetbird: (id: string, name: string, managementURL: string, deviceName: string, setupKeyCredentialId: string, login: string) =>
    G.NetworkProfileUpdateNetbird(id, name, managementURL, deviceName, setupKeyCredentialId, login) as unknown as Promise<NetworkProfileInfo>,
  networkProfileCreateTailscale: (name: string, controlURL: string, hostname: string, authKeyCredentialId: string, login: string) =>
    G.NetworkProfileCreateTailscale(name, controlURL, hostname, authKeyCredentialId, login) as unknown as Promise<NetworkProfileInfo>,
  networkProfileUpdateTailscale: (id: string, name: string, controlURL: string, hostname: string, authKeyCredentialId: string, login: string) =>
    G.NetworkProfileUpdateTailscale(id, name, controlURL, hostname, authKeyCredentialId, login) as unknown as Promise<NetworkProfileInfo>,
  networkProfileCreateOpenConnect: (name: string, config: OpenConnectConfig) =>
    G.NetworkProfileCreateOpenConnect({ name, config } as any) as unknown as Promise<NetworkProfileInfo>,
  networkProfileUpdateOpenConnect: (id: string, name: string, config: OpenConnectConfig) =>
    G.NetworkProfileUpdateOpenConnect(id, { name, config } as any) as unknown as Promise<NetworkProfileInfo>,
  /** configText: a freshly imported .ovpn (secrets included); "" on update keeps the stored one. */
  networkProfileCreateOpenVPN: (name: string, configText: string, config: OpenVPNConfig) =>
    G.NetworkProfileCreateOpenVPN({ name, config_text: configText, config } as any) as unknown as Promise<NetworkProfileInfo>,
  networkProfileUpdateOpenVPN: (id: string, name: string, configText: string, config: OpenVPNConfig) =>
    G.NetworkProfileUpdateOpenVPN(id, { name, config_text: configText, config } as any) as unknown as Promise<NetworkProfileInfo>,
  networkProfileCreateCheckpoint: (name: string, config: CheckpointConfig) =>
    G.NetworkProfileCreateCheckpoint({ name, config } as any) as unknown as Promise<NetworkProfileInfo>,
  networkProfileUpdateCheckpoint: (id: string, name: string, config: CheckpointConfig) =>
    G.NetworkProfileUpdateCheckpoint(id, { name, config } as any) as unknown as Promise<NetworkProfileInfo>,
  networkProfileSetLocalProxy: (id: string, cfg: LocalProxyConfig) =>
    G.NetworkProfileSetLocalProxy(id, cfg as any) as unknown as Promise<NetworkProfileInfo>,
  /** Open url ("" = blank) in the profile's isolated browser through its VPN. */
  networkProfileOpenBrowser: (id: string, url: string) =>
    G.NetworkProfileOpenBrowser(id, url) as unknown as Promise<{ pid: number }>,
  /** Open a web bookmark connection (through its network profile's browser, else the normal one). */
  connectionOpenWeb: (id: string) => G.ConnectionOpenWeb(id) as unknown as Promise<void>,
  networkSharedProxyGet: async (): Promise<{ config: SharedProxyConfig; listening: boolean }> => {
    const r = (await G.NetworkSharedProxyGet()) as unknown as [SharedProxyConfig, boolean];
    return { config: r[0], listening: r[1] };
  },
  networkSharedProxySet: (cfg: SharedProxyConfig) => G.NetworkSharedProxySet(cfg as any) as unknown as Promise<void>,
  networkSharedProxyDetails: () => G.NetworkSharedProxyDetails() as unknown as Promise<SharedProxyDetails>,
  bastionSessions: () => G.BastionSessions() as unknown as Promise<BastionSession[]>,
  networkSharedProxyWhich: (host: string) => G.NetworkSharedProxyWhich(host) as unknown as Promise<SharedProxyWhich>,
  ciRunnerGet: async (): Promise<{ config: CIRunnerConfig; status: CIRunnerStatus }> => {
    const r = (await G.CIRunnerGet()) as unknown as [CIRunnerConfig, CIRunnerStatus];
    return { config: r[0], status: r[1] };
  },
  /** token "" keeps the saved one; an imported config.toml brings its own. */
  ciRunnerSet: (cfg: CIRunnerConfig, token: string) => G.CIRunnerSet(cfg as any, token) as unknown as Promise<CIRunnerConfig>,
  ciRunnerStart: () => G.CIRunnerStart() as unknown as Promise<CIRunnerStatus>,
  ciRunnerStop: () => G.CIRunnerStop() as unknown as Promise<CIRunnerStatus>,
  ciRunnerLogs: () => G.CIRunnerLogs() as unknown as Promise<string>,
  networkProfileLocalProxyDetails: (id: string) =>
    G.NetworkProfileLocalProxyDetails(id) as unknown as Promise<LocalProxyDetails>,
  /** Connections and web bookmarks resolving to each profile, by profile id. */
  networkProfilesUsage: () =>
    G.NetworkProfilesUsage() as unknown as Promise<Record<string, { connections: number; web: number }>>,
  networkProfileTunnelInfo: async (id: string): Promise<VpnTunnelInfo | null> => {
    const raw = (await G.NetworkProfileTunnelInfo(id)) as unknown as string;
    return raw ? (JSON.parse(raw) as VpnTunnelInfo) : null;
  },
  pluginsStatus: () => G.PluginsStatus() as unknown as Promise<PluginInfo[]>,
  pluginDownload: (name: string) => G.PluginDownload(name) as unknown as Promise<string>,
  pluginRemove: (name: string) => G.PluginRemove(name),
  networkProfilePresence: (profileId: string) =>
    G.NetworkProfilePresence(profileId) as unknown as Promise<RemoteOwner>,
  wgBindPhysicalGet: () => G.WgBindPhysicalGet() as unknown as Promise<boolean>,
  wgBindPhysicalSet: (on: boolean) => G.WgBindPhysicalSet(on),
  networkProfileTakeOver: (profileId: string) =>
    G.NetworkProfileTakeOver(profileId) as unknown as Promise<number>,
  networkProfileConnectAnyway: (profileId: string) =>
    G.NetworkProfileConnectAnyway(profileId),
  networkProfileDisconnectRemote: (profileId: string) =>
    G.NetworkProfileDisconnectRemote(profileId) as unknown as Promise<number>,
  suggestNetbirdDeviceName: () =>
    G.SuggestNetbirdDeviceName() as unknown as Promise<string>,
  suggestTailscaleHostname: () =>
    G.SuggestTailscaleHostname() as unknown as Promise<string>,
  sshConnectTerminalSession: (terminalSessionId: string) =>
    nn(G.SshConnectTerminalSession(terminalSessionId)).then(recordVia),
  // null: nothing open to the connection (or Become needs a password).
  terminalSessionsStatus: (connectionId: string) =>
    G.TerminalSessionsStatus(connectionId) as unknown as Promise<TerminalSessionsStatus | null>,
  terminalSessionEnd: (id: string) => G.TerminalSessionEnd(id),
  terminalSessionEndByName: (connectionId: string, name: string) =>
    G.TerminalSessionEndByName(connectionId, name),
  terminalSessionsList: (connectionId: string) =>
    G.TerminalSessionsList(connectionId) as unknown as Promise<TerminalSession[]>,
  terminalSessionCreate: (connectionId: string, name: string) =>
    nn(G.TerminalSessionCreate(connectionId, name)) as Promise<TerminalSession>,
  /** Among these connected tabs of the row, the one on the session the
   *  row reaches now ("" for none). */
  terminalSessionOpenTab: (id: string, sessionIds: string[]) => G.TerminalSessionOpenTab(id, sessionIds) as Promise<string>,
  terminalSessionCreateWith: (connectionId: string, input: TerminalSessionInput) =>
    nn(G.TerminalSessionCreateWith(connectionId, input as any)) as Promise<TerminalSession>,
  terminalSessionUpdate: (id: string, input: TerminalSessionInput) =>
    nn(G.TerminalSessionUpdate(id, input as any)) as Promise<TerminalSession>,
  terminalSessionRename: (id: string, name: string) =>
    nn(G.TerminalSessionRename(id, name)) as Promise<TerminalSession>,
  terminalSessionDelete: (id: string) => G.TerminalSessionDelete(id),
  terminalSessionsReorder: (connectionId: string, ids: string[]) =>
    G.TerminalSessionsReorder(connectionId, ids),
  snippetsList: (connectionId: string) =>
    G.SnippetsList(connectionId) as unknown as Promise<Snippet[]>,
  snippetCreate: (input: SnippetInput) =>
    nn(G.SnippetCreate(input as any)) as Promise<Snippet>,
  snippetUpdate: (id: string, input: SnippetInput) =>
    nn(G.SnippetUpdate(id, input as any)) as Promise<Snippet>,
  snippetDelete: (id: string) => G.SnippetDelete(id),
  snippetLoadDefaults: () =>
    G.SnippetLoadDefaults() as unknown as Promise<number>,
  snippetSendToSession: (snippetId: string, sessionId: string) =>
    G.SnippetSendToSession(snippetId, sessionId),
  snippetSendToSessionVars: (snippetId: string, sessionId: string, vars: Record<string, string>) =>
    G.SnippetSendToSessionVars(snippetId, sessionId, vars),
  tcpdumpProbe: (sessionId: string) =>
    nn(G.TcpdumpProbe(sessionId)) as Promise<TcpdumpProbeResult>,
  tcpdumpListInterfaces: (sessionId: string) =>
    G.TcpdumpListInterfaces(sessionId) as unknown as Promise<string[]>,
  tcpdumpStart: (input: TcpdumpStartInput) =>
    G.TcpdumpStart(input as any) as unknown as Promise<string>,
  tcpdumpProvidePassword: (dumpId: string, password: string) =>
    G.TcpdumpProvidePassword(dumpId, password),
  tcpdumpStop: (dumpId: string) => G.TcpdumpStop(dumpId),
  tcpdumpCheckRoute: (sessionId: string, queries: TcpdumpRouteQuery[]) =>
    G.TcpdumpCheckRoute(sessionId, queries as any) as unknown as Promise<RouteResult[]>,
  tcpdumpActiveForSession: (sessionId: string) =>
    nn(G.TcpdumpActiveForSession(sessionId)) as Promise<TcpdumpActiveInfo>,
  tcpdumpSnapshot: (dumpId: string) =>
    nn(G.TcpdumpSnapshot(dumpId)) as Promise<TcpdumpSnapshotResult>,
  logtailStart: (input: LogTailStartInput) =>
    G.LogTailStart(input as any) as unknown as Promise<string>,
  containerEngineProbe: (sessionId: string) =>
    nn(G.ContainerEngineProbe(sessionId)) as Promise<ContainerProbeResult>,
  containerList: (sessionId: string, engine: string, elevate = false) =>
    (G.ContainerList(sessionId, engine, elevate) ?? []) as unknown as Promise<ContainerInfo[]>,
  composeProjectList: (sessionId: string, engine: string, elevate = false) =>
    (G.ComposeProjectList(sessionId, engine, elevate) ?? []) as unknown as Promise<string[]>,
  logtailStop: (tailId: string) => G.LogTailStop(tailId),
  logtailProvidePassword: (tailId: string, password: string) =>
    G.LogTailProvidePassword(tailId, password),
  logtailActiveForSession: (sessionId: string) =>
    nn(G.LogTailActiveForSession(sessionId)) as Promise<LogTailActiveInfo>,
  logtailSnapshot: (tailId: string) =>
    nn(G.LogTailSnapshot(tailId)) as Promise<LogTailSnapshotResult>,
  windowOpenLogtail: (sessionId: string) =>
    G.WindowOpenLogtail(sessionId) as unknown as Promise<string>,
  logtailNotifyRedocked: (sessionId: string) =>
    G.LogTailNotifyRedocked(sessionId),
  recordingStart: (sessionId: string) =>
    nn(G.RecordingStart(sessionId)) as Promise<RecordingState>,
  recordingStop: (sessionId: string) =>
    nn(G.RecordingStop(sessionId)) as Promise<RecordingState>,
  recordingActive: () =>
    G.RecordingActive() as unknown as Promise<RecordingState[]>,
  recordingsDir: () => G.RecordingsDir() as unknown as Promise<string>,
  recordingsPickDir: () =>
    G.RecordingsPickDir() as unknown as Promise<string>,
  recordingsOpenDir: () => G.RecordingsOpenDir(),
  recordingsList: () =>
    G.RecordingsList() as unknown as Promise<RecordingFileInfo[]>,
  recordingRead: (path: string) =>
    G.RecordingRead(path) as unknown as Promise<string>,
  recordingDelete: (path: string) => G.RecordingDelete(path),
  // Every opkssh credential's current cert as a start/end window, for the
  // status bar's expiry warning. Empty while the vault is locked.
  // Browser sign-in now, ahead of expiry. Resolves when it finishes;
  // rejects on failure, timeout, or opksshSignInCancel.
  opksshSignIn: (credentialId: string) => G.OpksshSignIn(credentialId) as unknown as Promise<void>,
  opksshSignInCancel: (credentialId: string) => G.OpksshSignInCancel(credentialId) as unknown as Promise<void>,
  opksshCertLifetimes: () =>
    G.OpksshCertLifetimes() as unknown as Promise<OpksshCertLifetime[] | null>,
  opksshCertStatus: (credentialId: string) =>
    nn(G.OpksshCertStatus(credentialId)) as Promise<OpksshCertStatus>,
  syncConfigGet: () => G.SyncConfigGet() as unknown as Promise<SyncConfig>,
  syncConfigSet: (url: string, username: string, webdavPassword: string, passphrase: string) =>
    G.SyncConfigSet(url, username, webdavPassword, passphrase),
  syncTransportSet: (transport: string) => G.SyncTransportSet(transport),
  syncPassphraseSet: (passphrase: string) => G.SyncPassphraseSet(passphrase),
  syncSftpConfigSet: (input: SyncSftpConfigInput) =>
    G.SyncSftpConfigSet(input as any),
  oauthRedirectUri: () => G.OAuthRedirectURI() as Promise<string>,
  dropboxConfigSet: (appKey: string, folder: string) =>
    G.DropboxConfigSet(appKey, folder),
  dropboxConnect: () => G.DropboxConnect(),
  dropboxDisconnect: () => G.DropboxDisconnect(),
  onedriveConfigSet: (clientId: string, accountType: string) =>
    G.OneDriveConfigSet(clientId, accountType),
  onedriveConnect: () => G.OneDriveConnect(),
  onedriveDisconnect: () => G.OneDriveDisconnect(),
  gdriveConfigSet: (clientId: string, clientSecret: string) =>
    G.GDriveConfigSet(clientId, clientSecret),
  gdriveConnect: () => G.GDriveConnect(),
  gdriveDisconnect: () => G.GDriveDisconnect(),
  syncStatus: () => nn(G.SyncStatus()) as Promise<SyncStatusResult>,
  syncPush: (force: boolean) =>
    nn(G.SyncPush(force)) as Promise<{ generation: number; snapshot_size: number }>,
  syncPull: () =>
    nn(G.SyncPull()) as Promise<{ generation: number; device: string; updated_at: string }>,
  /** Applies the vault a pull left waiting, given its passphrase; that one is
   *  this machine's from then on. */
  syncAdoptVault: (passphrase: string) => G.SyncAdoptVault(passphrase) as unknown as Promise<string>,
  /** A pulled vault comes in with the next start. */
  syncVaultPending: () => G.SyncVaultPending() as unknown as Promise<boolean>,
  /** vault_waits: the pull is done only with syncAdoptVault, nothing is kept for a restart.
   *  local_changes: with onlyIfClean, nothing was pulled as there are unpushed edits here. */
  syncPullLive: (onItsOwn = false, onlyIfClean = false) =>
    nn(G.SyncPullLive(onItsOwn, onlyIfClean)) as Promise<{ generation: number; device: string; updated_at: string; vault_restart_needed: boolean; vault_waits: boolean; local_changes: boolean }>,
  syncAutoApplySet: (enabled: boolean) => G.SyncAutoApplySet(enabled),
  syncAutoSet: (enabled: boolean, checkMinutes: number) =>
    G.SyncAutoSet(enabled, checkMinutes),
  appRelaunch: () => G.AppRelaunch(),
  windowChromeGet: () => nn(G.WindowChromeGet()) as Promise<WindowChrome>,
  windowChromeSetCompact: (on: boolean) => G.WindowChromeSetCompact(on),
  httpDo: (req: HttpRequest) =>
    nn(G.HttpDo(req as any)) as Promise<HttpResponse>,
  batchExec: (input: BatchExecInput) =>
    G.BatchExec(input as any) as unknown as Promise<BatchHostResult[]>,
  workspacesList: () =>
    G.WorkspacesList() as unknown as Promise<Workspace[]>,
  workspaceCreate: (name: string, layoutJSON: string) =>
    nn(G.WorkspaceCreate(name, layoutJSON)) as Promise<Workspace>,
  workspaceUpdate: (id: string, name: string, layoutJSON: string) =>
    nn(G.WorkspaceUpdate(id, name, layoutJSON)) as Promise<Workspace>,
  workspaceDelete: (id: string) => G.WorkspaceDelete(id),
  workspaceTouchLastOpened: (id: string) => G.WorkspaceTouchLastOpened(id),
  connectionRevealPassword: (connectionId: string) =>
    G.ConnectionRevealPassword(connectionId) as unknown as Promise<string>,

  // ----- multi-window -----
  windowDetachTab: (tabId: string, sessions: string, layout: string) =>
    G.WindowDetachTab(tabId, sessions, layout) as unknown as Promise<string>,
  windowDetachTabAt: (tabId: string, screenX: number, screenY: number, sessions: string, layout: string) =>
    G.WindowDetachTabAt(tabId, screenX, screenY, sessions, layout) as unknown as Promise<string>,
  windowRedockTab: (tabId: string, sessions: string, layout: string) =>
    G.WindowRedockTab(tabId, sessions, layout),
  windowCloseSelf: (windowName: string) => G.WindowCloseSelf(windowName),
  windowStartTabDrag: (tabId: string, sessions: string, layout: string, dragId: string) =>
    G.WindowStartTabDrag(tabId, sessions, layout, dragId),
  windowStartTabDragFrom: (source: string, tabId: string, sessions: string, layout: string, dragId: string) =>
    G.WindowStartTabDragFrom(source, tabId, sessions, layout, dragId),
  windowAcceptTabDrag: () =>
    G.WindowAcceptTabDrag() as unknown as Promise<{ tab_id: string; sessions: string; layout: string; drag_id?: string } | null>,
  windowAcceptTabDragAs: (target: string) =>
    G.WindowAcceptTabDragAs(target) as unknown as Promise<{ tab_id: string; sessions: string; layout: string; drag_id?: string } | null>,
  windowTabDragDone: (dragId: string) => G.WindowTabDragDone(dragId),
  windowTabDragFailed: (dragId: string) => G.WindowTabDragFailed(dragId),
  windowCancelTabDrag: (dragId: string) => G.WindowCancelTabDrag(dragId) as Promise<boolean>,
  windowCancelTabDragStatus: (dragId: string) => G.WindowCancelTabDragStatus(dragId) as Promise<"cleared" | "claimed" | "superseded">,
  revealInMainWindow: (kind: "folder" | "connection" | "settings" | "network-profile", id: string) => G.RevealInMainWindow(kind, id),
  setDetachedWindowTitle: (name: string, title: string) => G.SetDetachedWindowTitle(name, title),
  detachedSessionSave: (window: string, tabs: string) => G.DetachedSessionSave(window, tabs),
  detachedSessionTake: (): Promise<string[]> => G.DetachedSessionTake(),
  windowListTargets: (callerName: string) =>
    G.WindowListTargets(callerName) as unknown as Promise<{ name: string; label: string }[]>,
  windowSendTab: (callerName: string, targetName: string, tabId: string, sessions: string, layout: string) =>
    G.WindowSendTab(callerName, targetName, tabId, sessions, layout),
  connectionCopyInfo: (connectionId: string) =>
    G.ConnectionCopyInfo(connectionId) as unknown as Promise<{
      username: string;
      hostname: string;
      port: number;
      has_password: boolean;
      ssh_command: string;
    }>,
  sshActiveSessions: () =>
    G.SshActiveSessions() as unknown as Promise<
      { session_id: string; connection_id: string; name: string; hostname: string; terminal_session_id?: string }[]
    >,
  sshActiveSessionCount: () => G.SshActiveSessionCount() as unknown as Promise<number>,
  confirmQuit: () => G.ConfirmQuit(),
  launchExternalTerminal: (connectionId: string, kind: string) =>
    G.LaunchExternalTerminal(connectionId, kind) as unknown as Promise<void>,
  openNativeTerminal: (kind: string) =>
    G.OpenNativeTerminal(kind) as unknown as Promise<void>,

  localShellOpen: (kind: string, dir: string, cols: number, rows: number) =>
    G.LocalShellOpen(kind, dir, cols, rows) as unknown as Promise<{
      session_id: string;
      kind: string;
      display: string;
    }>,
  // Whether to say now that the local shell can use the connections.
  shellSshOffer: () => G.ShellSSHOffer() as unknown as Promise<boolean>,
  // What to type after ssh in the local shell; "" = not reachable there.
  shellSshName: (id: string) => G.ShellSSHName(id) as unknown as Promise<string>,
  // Open a saved "local" connection: a local PTY running its
  // initial_command (telnet client, serial console, "claude", ...).
  localConnect: (connectionId: string) =>
    G.LocalConnect(connectionId) as unknown as Promise<{
      session_id: string;
      kind: string;
      display: string;
    }>,
  localShellWrite: (sessionId: string, dataB64: string) =>
    G.LocalShellWrite(sessionId, dataB64),
  localShellWriteCommand: (sessionId: string, dataB64: string) =>
    G.LocalShellWriteCommand(sessionId, dataB64),
  localShellResize: (sessionId: string, cols: number, rows: number) =>
    G.LocalShellResize(sessionId, cols, rows),
  localShellDisconnect: (sessionId: string) => G.LocalShellDisconnect(sessionId),
  localShellGetScrollback: (sessionId: string) =>
    G.LocalShellGetScrollback(sessionId) as unknown as Promise<{ b64?: string; cum: number; lines?: number; marks?: CommandMark[] | null; ended?: { reason?: string } }>,
  localShellList: () =>
    G.LocalShellList() as unknown as Promise<
      // connection_id / name: set when a saved local connection opened
      // the shell, empty for an ad-hoc one.
      { session_id: string; kind: string; display: string; connection_id: string; name: string }[]
    >,

  // VNC console. Each open returns a loopback ws URL (single-use token)
  // plus an optional RFB password noVNC presents.
  vncOpenProxmox: (folderId: string, entryId: string) =>
    G.VncOpenProxmox(folderId, entryId) as unknown as Promise<VncSession>,
  vncOpenConnection: (connectionId: string) =>
    G.VncOpenConnection(connectionId) as unknown as Promise<VncSession>,
  vncOpenPinnedProxmox: (connectionId: string) =>
    G.VncOpenPinnedProxmox(connectionId) as unknown as Promise<VncSession>,
  vncClose: (sessionId: string) => G.VncClose(sessionId),
  vncLastError: (sessionId: string) =>
    G.VncLastError(sessionId) as unknown as Promise<string>,
  vncSessionList: () =>
    G.VncSessionList() as unknown as Promise<VncSession[]>,
  clipboardGetText: () => G.ClipboardGetText() as unknown as Promise<string>,
  clipboardSetText: (text: string) =>
    G.ClipboardSetText(text) as unknown as Promise<boolean>,
  setConnectionVncPassword: (connectionId: string, password: string) =>
    G.SetConnectionVncPassword(connectionId, password),
  clearConnectionVncPassword: (connectionId: string) =>
    G.ClearConnectionVncPassword(connectionId),
  getConnectionHasVncPassword: (connectionId: string) =>
    G.GetConnectionHasVncPassword(connectionId) as unknown as Promise<boolean>,

  // Database tab. dbOpen does no I/O; the tree calls may wait for the SSH
  // session (and its prompts) on a cold tab. dbRun is not bounded: dbCancel
  // stops it.
  dbOpen: (connectionId: string, targetId: string) => nn(G.DbOpen(connectionId, targetId)) as Promise<DbHandleInfo>,
  dbOpenWithLogin: (connectionId: string, targetId: string, user: string, password: string) =>
    nn(G.DbOpenWithLogin(connectionId, targetId, user, password)) as Promise<DbHandleInfo>,
  dbSetDefault: (connectionId: string, targetId: string) =>
    G.DbSetDefault(connectionId, targetId) as unknown as Promise<void>,
  dbRemove: (connectionId: string, targetId: string) =>
    G.DbRemove(connectionId, targetId) as unknown as Promise<void>,
  dbSaveLogin: (connectionId: string, targetId: string, name: string, user: string, password: string) =>
    G.DbSaveLogin(connectionId, targetId, name, user, password) as unknown as Promise<string>,
  dbStatus: (id: string) => nn(G.DbStatus(id)) as Promise<DbHandleInfo>,
  dbClose: (id: string) => G.DbClose(id) as unknown as Promise<void>,
  dbList: () => G.DbList() as unknown as Promise<DbHandleInfo[] | null>,
  dbInfo: (id: string) => nn(G.DbInfo(id)) as Promise<DbServerInfo>,
  dbDatabases: (id: string) => G.DbDatabases(id) as unknown as Promise<DbDatabase[] | null>,
  dbObjects: (id: string, database: string, system: boolean) =>
    G.DbObjects(id, database, system) as unknown as Promise<DbObject[] | null>,
  dbDescribe: (id: string, database: string, schema: string, name: string) =>
    nn(G.DbDescribe(id, database, schema, name)) as Promise<DbTableDetail>,
  dbBrowse: (id: string, database: string, schema: string, name: string, where: DbCond[], order: DbOrder[], offset: number, limit: number) =>
    nn(G.DbBrowse(id, database, schema, name, where as any, order as any, offset, limit)) as Promise<DbResult>,
  dbReferencedBy: (id: string, database: string, schema: string, name: string) =>
    G.DbReferencedBy(id, database, schema, name).then((r: any) => (r ?? []) as DbForeignKey[]),
  dbSchemaGraph: (id: string, database: string, schema: string) =>
    G.DbSchemaGraph(id, database, schema).then((r: any) => ({ tables: r?.tables ?? [], foreign_keys: r?.foreign_keys ?? [] }) as DbSchemaGraph),
  dbActivity: (id: string, onTimer: boolean) => nn(G.DbActivity(id, onTimer)) as Promise<DbResult>,
  dbKill: (id: string, sessionID: string, endSession: boolean) => G.DbKill(id, sessionID, endSession) as Promise<void>,
  dbRun: (id: string, tabKey: string, database: string, script: string, maxRows: number) =>
    nn(G.DbRun(id, tabKey, database, script, maxRows)) as Promise<DbRunResult>,
  dbCancel: (id: string, tabKey: string) => G.DbCancel(id, tabKey) as unknown as Promise<void>,
  dbCloseTab: (id: string, tabKey: string) => G.DbCloseTab(id, tabKey) as unknown as Promise<void>,
  dbTabInTx: (id: string, tabKey: string) => G.DbTabInTx(id, tabKey) as unknown as Promise<boolean>,
  dbStatementAt: (engine: string, script: string, offset: number) =>
    G.DbStatementAt(engine, script, offset) as unknown as Promise<DbStmt | null>,
  dbIsWrite: (engine: string, script: string) =>
    G.DbIsWrite(engine, script) as unknown as Promise<string[] | null>,
  dbSetTabState: (id: string, state: string) => G.DbSetTabState(id, state) as unknown as Promise<void>,
  dbGetTabState: (id: string) => G.DbGetTabState(id) as unknown as Promise<string>,

  // Kafka tab. kafkaOpen does no I/O; the data calls may wait for the SSH
  // session (and its prompts) on a cold tab.
  kafkaOpen: (connectionId: string) =>
    nn(G.KafkaOpen(connectionId)) as Promise<KafkaClusterInfo>,
  kafkaStatus: (clusterId: string) =>
    nn(G.KafkaStatus(clusterId)) as Promise<KafkaClusterInfo>,
  kafkaClose: (clusterId: string) => G.KafkaClose(clusterId) as unknown as Promise<void>,
  kafkaList: () => G.KafkaList() as unknown as Promise<KafkaClusterInfo[]>,
  kafkaOverview: (clusterId: string) =>
    nn(G.KafkaOverview(clusterId)) as Promise<KafkaOverview>,
  kafkaTopics: (clusterId: string, includeInternal: boolean) =>
    G.KafkaTopics(clusterId, includeInternal) as unknown as Promise<KafkaTopicSummary[] | null>,
  kafkaTopicDetail: (clusterId: string, topic: string) =>
    nn(G.KafkaTopicDetail(clusterId, topic)) as Promise<KafkaTopicDetail>,
  kafkaTopicMetrics: (clusterId: string, topic: string, onTimer: boolean) =>
    nn(G.KafkaTopicMetrics(clusterId, topic, onTimer)) as Promise<KafkaTopicMetrics>,
  kafkaConsumeStart: (clusterId: string, req: KafkaConsumeRequest) =>
    G.KafkaConsumeStart(clusterId, req as any) as unknown as Promise<string>,
  kafkaConsumeSnapshot: (consumerId: string, after: number, max: number) =>
    nn(G.KafkaConsumeSnapshot(consumerId, after, max)) as Promise<KafkaConsumeSnapshot>,
  kafkaConsumeStop: (consumerId: string) =>
    G.KafkaConsumeStop(consumerId) as unknown as Promise<void>,
  kafkaConsumeHalt: (consumerId: string) =>
    G.KafkaConsumeHalt(consumerId) as unknown as Promise<void>,
  kafkaConsumeMessage: (consumerId: string, seq: number) =>
    nn(G.KafkaConsumeMessage(consumerId, seq)) as Promise<KafkaMessage>,
  // Topic tabs and consumers of a handle, kept by the backend for a window
  // that did not open them (detach, redock, reload).
  kafkaGetTabState: (clusterId: string) =>
    nn(G.KafkaGetTabState(clusterId)) as Promise<{ topics: string[]; consumers: { id: string; request: KafkaConsumeRequest }[] }>,
  kafkaSetOpenTopics: (clusterId: string, topics: string[]) =>
    G.KafkaSetOpenTopics(clusterId, topics) as unknown as Promise<void>,
  kafkaConsumeExport: (consumerId: string, topic: string, filter: string) =>
    nn(G.KafkaConsumeExport(consumerId, topic, filter)) as Promise<{ path: string; records: number }>,
  kafkaProduce: (clusterId: string, req: KafkaProduceRequest) =>
    nn(G.KafkaProduce(clusterId, req as any)) as Promise<KafkaProduceResult>,
  kafkaCreateTopic: (clusterId: string, input: { name: string; partitions: number; replication_factor: number; configs: Record<string, string> }) =>
    G.KafkaCreateTopic(clusterId, input as any) as unknown as Promise<void>,
  kafkaDeleteTopic: (clusterId: string, topic: string) =>
    G.KafkaDeleteTopic(clusterId, topic) as unknown as Promise<void>,
  kafkaAlterTopicConfig: (clusterId: string, topic: string, set: Record<string, string>, remove: string[]) =>
    G.KafkaAlterTopicConfig(clusterId, topic, set, remove) as unknown as Promise<void>,
  kafkaSetPartitions: (clusterId: string, topic: string, total: number) =>
    G.KafkaSetPartitions(clusterId, topic, total) as unknown as Promise<void>,
  kafkaSetReplicationFactor: (clusterId: string, topic: string, rf: number) =>
    G.KafkaSetReplicationFactor(clusterId, topic, rf) as unknown as Promise<void>,
  kafkaTruncate: (clusterId: string, topic: string) =>
    G.KafkaTruncate(clusterId, topic) as unknown as Promise<void>,
  kafkaGroups: (clusterId: string) =>
    G.KafkaGroups(clusterId) as unknown as Promise<KafkaGroupSummary[] | null>,
  kafkaGroup: (clusterId: string, group: string) =>
    nn(G.KafkaGroup(clusterId, group)) as Promise<KafkaGroupDetail>,
  kafkaResetGroupOffsets: (clusterId: string, req: KafkaResetGroupRequest) =>
    G.KafkaResetGroupOffsets(clusterId, req as any) as unknown as Promise<void>,
  kafkaDeleteGroup: (clusterId: string, group: string) =>
    G.KafkaDeleteGroup(clusterId, group) as unknown as Promise<void>,

  dynamicFolderCreate: (input: {
    parent_id?: string | null;
    name: string;
    settings: any;
    provider: string;
    config: Record<string, any>;
    refresh_seconds: number;
  }) => G.DynamicFolderCreate(input as any) as unknown as Promise<{ id: string; name: string; parent_id: string | null }>,
  // This app's device name at a catalog, and renaming it (revision 31).
  catalogDeviceName: (catalogId: string) => G.CatalogDeviceName(catalogId) as unknown as Promise<string>,
  catalogRenameDevice: (catalogId: string, name: string) =>
    G.CatalogRenameDevice(catalogId, name) as unknown as Promise<void>,
  dynamicFolderUpdate: (input: {
    folder_id: string;
    provider: string;
    config: Record<string, any>;
    refresh_seconds: number;
  }) => G.DynamicFolderUpdate(input as any),
  dynamicFolderGet: (folderId: string) =>
    G.DynamicFolderGet(folderId) as unknown as Promise<{
      folder_id: string;
      provider: string;
      config: Record<string, any>;
      refresh_seconds: number;
      last_pulled_at: number | null;
      last_error: string;
    } | null>,
  // What is remembered for one dynamic host (username / credential id,
  // "" = not remembered); set with both empty forgets it.
  dynamicEntryPrefGet: (entryId: string) =>
    G.DynamicEntryPrefGet(entryId) as unknown as Promise<{ username: string; credential_id: string } | null>,
  dynamicEntryPrefSet: (entryId: string, username: string, credentialId: string) =>
    G.DynamicEntryPrefSet(entryId, username, credentialId) as unknown as Promise<void>,
  // Disable or enable one inventory host (kept across refreshes).
  dynamicEntrySetDisabled: (entryId: string, disabled: boolean) =>
    G.DynamicEntrySetDisabled(entryId, disabled) as unknown as Promise<void>,
  // "Use in the local shell" of one inventory host, "" = the folder's.
  dynamicEntrySetShell: (entryId: string, value: "" | "on" | "off") =>
    G.DynamicEntrySetShell(entryId, value) as unknown as Promise<void>,
  // A password saved at the host's connect prompt (kept in the vault).
  dynamicEntryHasPassword: (entryId: string) =>
    G.DynamicEntryHasPassword(entryId) as unknown as Promise<"yes" | "no" | "unknown">,
  dynamicEntryForgetPassword: (entryId: string) =>
    G.DynamicEntryForgetPassword(entryId) as unknown as Promise<void>,
  dynamicFoldersList: () =>
    G.DynamicFoldersList() as unknown as Promise<Array<{
      folder_id: string;
      provider: string;
      config: Record<string, any>;
      refresh_seconds: number;
      last_pulled_at: number | null;
      last_error: string;
    }>>,
  // Hosts the app adds to the user's ssh config (in a file of its own).
  credentialSessions: (id: string) => G.CredentialSessions(id) as unknown as Promise<CredentialSession[] | null>,
  /** The file and line the host is written at now. */
  sshConfigHostPlace: (folderId: string, name: string) =>
    G.SSHConfigHostPlace(folderId, name) as unknown as Promise<{ path: string; line: number }>,
  /** Opens it there in the user's text editor. */
  sshConfigHostOpen: (folderId: string, name: string) => G.SSHConfigHostOpen(folderId, name) as unknown as Promise<void>,
  sshConfigHostGet: (folderId: string, name: string) =>
    G.SSHConfigHostGet(folderId, name) as unknown as Promise<SshConfigHost>,
  sshConfigHostSave: (folderId: string, host: SshConfigHost, was: SshConfigHost | null, includeIn: string) =>
    G.SSHConfigHostSave(folderId, host as any, was as any, includeIn) as unknown as Promise<{
      needs_include: boolean; include: string; config: string; new_config: boolean;
      backup: string; hidden: boolean; entry_id: string;
    }>,
  sshConfigHostUsers: (name: string) => G.SSHConfigHostUsers(name) as unknown as Promise<{ hosts: string[] | null; unread: string[] | null }>,
  sshConfigHostRemove: (folderId: string, name: string) =>
    G.SSHConfigHostRemove(folderId, name) as unknown as Promise<void>,
  dynamicFolderRefreshNow: (folderId: string) =>
    G.DynamicFolderRefreshNow(folderId),
  dynamicFolderPreviewHosts: (provider: string, config: Record<string, any>) =>
    G.DynamicFolderPreviewHosts(provider, config) as unknown as Promise<Array<{
      external_id: string;
      name: string;
      public_ip: string;
      private_ip: string;
      status: string;
    }>>,
  dynamicEntriesList: (folderId: string) =>
    G.DynamicEntriesList(folderId) as unknown as Promise<Array<{
      id: string;
      external_id: string;
      name: string;
      hostname: string;
      kind: string;
      status: string;
      tags: string[];
      raw?: any;
      // The host itself is disabled (a folder above may be too).
      disabled?: boolean;
      // Its own "Use in the local shell"; unset = the folder's.
      shell_ssh?: boolean;
    }>>,
  sshQuickConnect: (input: { target: string; credential_id?: string; folder_id?: string }) =>
    (G.SshQuickConnect({ target: input.target, credential_id: input.credential_id ?? "", folder_id: input.folder_id ?? "" } as any) as unknown as Promise<{
      session_id: string; network_via?: string; connection_id: string; name: string; hostname: string;
    }>).then(recordVia),
  quickConnectionSave: (quickId: string, name: string) =>
    G.QuickConnectionSave(quickId, name) as unknown as Promise<Connection>,
  sshConnectDynamic: (folderId: string, entryId: string) =>
    (G.SshConnectDynamic(folderId, entryId) as unknown as Promise<{ session_id: string }>).then(recordVia),
  sshConnectDynamicWithOverride: (folderId: string, entryId: string, overrideCredentialId: string) =>
    (G.SshConnectDynamicWithOverride(folderId, entryId, overrideCredentialId) as unknown as Promise<{ session_id: string }>).then(recordVia),
  sshConnectDynamicAdvanced: (folderId: string, entryId: string, overrideCredentialId: string, overrideUsername: string, overridePassword: string) =>
    (G.SshConnectDynamicAdvanced(folderId, entryId, overrideCredentialId, overrideUsername, overridePassword) as unknown as Promise<{ session_id: string }>).then(recordVia),
  sshConnectDynamicWithJumpOverride: (folderId: string, entryId: string, overrideCredentialId: string, overrideUsername: string, overridePassword: string, jumpHostOverride: string, jumpCredentialOverride: string) =>
    (G.SshConnectDynamicWithJumpOverride(folderId, entryId, overrideCredentialId, overrideUsername, overridePassword, jumpHostOverride, jumpCredentialOverride) as unknown as Promise<{ session_id: string }>).then(recordVia),
  pinDynamicEntry: (input: {
    folder_id: string;
    entry_id: string;
    target_folder_id?: string;
    name?: string;
    override_credential_id?: string;
    tags?: string[];
  }) => G.PinDynamicEntry(input as any) as unknown as Promise<any>,
  unpinConnection: (connectionId: string) =>
    G.UnpinConnection(connectionId) as unknown as Promise<string>,
  // An inventory host linked to an existing connection (dyn_links.go).
  dynamicEntryLinksList: () => G.DynamicEntryLinksList() as unknown as Promise<DynamicEntryLink[]>,
  dynamicEntryLink: (folderId: string, entryId: string, connectionId: string) =>
    G.DynamicEntryLink(folderId, entryId, connectionId) as unknown as Promise<DynamicEntryLink>,
  dynamicEntryUnlink: (connectionId: string) =>
    G.DynamicEntryUnlink(connectionId) as unknown as Promise<string>,
  convertDynamicFolderToStatic: (folderId: string) =>
    G.ConvertDynamicFolderToStatic(folderId) as unknown as Promise<number>,
  checkForUpdate: () =>
    G.CheckForUpdate() as unknown as Promise<{
      current: string;
      latest: string;
      is_newer: boolean;
      changelog_url: string;
      download_url: string;
      download_size?: number;
      released_at: string;
      error?: string;
    }>,
  // No url / script-path params: the backend downloads and applies
  // only what it derived from its own update check.
  // allowDevReplace: pass true only after the user confirmed that a
  // development build may be overwritten by a release. The backend
  // refuses the first call so the prompt cannot be skipped.
  downloadUpdate: (allowDevReplace = false) =>
    G.DownloadUpdate(allowDevReplace) as unknown as Promise<{
      staged_path: string;
      size: number;
      sha256: string;
      verified: boolean;
      apply_script?: string;
      needs_restart: boolean;
    }>,
  applyUpdate: () => G.ApplyUpdate(),
  // Linux only in practice; every other platform reports kind "native"
  // and can_offer false, so callers need no platform check.
  getInstallState: () =>
    G.GetInstallState() as unknown as Promise<{
      kind: "package" | "user" | "loose" | "native";
      exe_path: string;
      target_path: string;
      can_offer: boolean;
      desktop_entry: boolean;
      installed_version: string;
      replaces: boolean;
    }>,
  installToUserPrefix: () => G.InstallToUserPrefix() as unknown as Promise<string>,
  // Restarts from the freshly installed copy rather than the running
  // one, which is still the binary the user downloaded.
  relaunchFromInstall: (path: string) => G.RelaunchFromInstall(path),
  // Removes the launcher entry, icons and the installed copy. Returns
  // false when there was nothing to remove. User data is untouched.
  uninstallUserPrefix: () => G.UninstallUserPrefix() as unknown as Promise<boolean>,
  // [dark, known] - known is false when the platform never reported,
  // in which case prefers-color-scheme stays authoritative.
  osPrefersDark: () => G.OsPrefersDark() as unknown as Promise<[boolean, boolean]>,
  fetchReleaseNotes: (version: string) =>
    G.FetchReleaseNotes(version) as unknown as Promise<{
      version: string;
      released_at: string;
      notes_md: string;
      error?: string;
    }>,
  fetchReleaseNotesRange: (fromVersion: string, toVersion: string) =>
    G.FetchReleaseNotesRange(fromVersion, toVersion) as unknown as Promise<{
      version: string;
      released_at: string;
      notes_md: string;
      error?: string;
    }[]>,

  pickSSHConfigFile: () => G.PickSSHConfigFile() as unknown as Promise<string>,
  pickAnsibleInventoryFile: () =>
    G.PickAnsibleInventoryFile() as unknown as Promise<string>,
  pickPuttyKeyFile: () =>
    G.PickPuttyKeyFile() as unknown as Promise<string>,

  forwardsList: (connectionId: string) =>
    G.ForwardsList(connectionId) as unknown as Promise<PortForward[]>,
  forwardsListAll: () => G.ForwardsListAll() as unknown as Promise<PortForward[]>,
  forwardsCreate: (input: ForwardCreateInput) =>
    G.ForwardsCreate(input as any) as unknown as Promise<PortForward>,
  forwardsUpdate: (input: ForwardUpdateInput) =>
    G.ForwardsUpdate(input as any) as unknown as Promise<PortForward>,
  forwardsDelete: (id: string) => G.ForwardsDelete(id),
  forwardsSetBookmarks: (forwardId: string, bookmarks: ProxyBookmark[]) =>
    G.ForwardsSetBookmarks(forwardId, bookmarks as any),

  forwardsActive: (sessionId: string) =>
    G.ForwardsActive(sessionId) as unknown as Promise<ForwardStatus[]>,
  forwardsOverview: () => G.ForwardsOverview() as unknown as Promise<ActiveForward[]>,
  forwardsStart: (forwardId: string, sessionId: string) =>
    G.ForwardsStart(forwardId, sessionId) as unknown as Promise<ForwardStatus>,
  forwardsStartFreePort: (forwardId: string, sessionId: string) =>
    G.ForwardsStartFreePort(forwardId, sessionId) as unknown as Promise<ForwardStatus>,
  forwardsPortCheck: (addr: string, port: number, excludeId = "") =>
    G.ForwardsPortCheck(addr, port, excludeId) as unknown as Promise<PortCheckResult>,
  forwardsStop: (forwardId: string) => G.ForwardsStop(forwardId),

  // Tunnel manager (app_tunnels.go). Start/stop return at once; state
  // changes arrive as the "tunnels_changed" event.
  tunnelsList: () => G.TunnelsList() as unknown as Promise<TunnelInfo[]>,
  tunnelStart: (connectionId: string) => G.TunnelStart(connectionId),
  // One forward of a connection that is not open: no shell, no other forward.
  forwardStartAlone: (forwardId: string, freePort = false) =>
    G.ForwardStartAlone(forwardId, freePort) as unknown as Promise<ForwardStatus>,
  tunnelStop: (connectionId: string) => G.TunnelStop(connectionId),
  tunnelsAutostart: () => G.TunnelsAutostart() as unknown as Promise<number>,
  sshGiveInternet: (sessionId: string, remotePort: number, allowInternal = false) =>
    G.SshGiveInternet(sessionId, remotePort, allowInternal) as unknown as Promise<GiveInternetResult>,
  sshLaunchBrowser: (forwardId: string, url: string) =>
    G.SshLaunchBrowser(forwardId, url) as unknown as Promise<{ pid: number }>,

  // MCP bridge: share live sessions with an external LLM.
  /** despite: the marks (mcpSessionMarked) the user confirmed sharing it with. */
  mcpShareSession: (sessionId: string, level: McpGrantLevel, despite: string) =>
    G.McpShareSession(sessionId, level, despite),
  /** The marks (sensitive, disabled) on its connection, "" for none. */
  mcpSessionMarked: (sessionId: string) => G.McpSessionMarked(sessionId),
  mcpUnshareSession: (sessionId: string) => G.McpUnshareSession(sessionId),
  mcpListGrants: () => G.McpListGrants() as unknown as Promise<McpGrantInfo[]>,
  mcpApprovalRespond: (approvalId: string, decision: McpDecision) =>
    G.McpApprovalRespond(approvalId, decision),
  mcpActivityList: (sessionId: string) =>
    G.McpActivityList(sessionId) as unknown as Promise<McpActivity[]>,
  // Store-wide "manage" grant: lets the LLM stage folder/connection/forward
  // provisioning plans (create_* tools), committed only after an approval modal.
  mcpSetManageStore: (on: boolean) => G.McpSetManageStore(on),
  mcpGetManageStore: () => G.McpGetManageStore() as unknown as Promise<boolean>,
  appExePath: () => G.AppExePath() as unknown as Promise<string>,
  appWslExePath: () => G.AppWslExePath() as unknown as Promise<string>,
  // Claude Desktop reads its MCP servers from a JSON file at startup; these
  // inspect and merge into it (never replace - the user has other servers).
  claudeDesktopStatus: () =>
    G.ClaudeDesktopStatus() as unknown as Promise<ClaudeDesktopInfo>,
  // Registration status plus whether it still points at this binary.
  // Installing moves the executable; the registration does not follow
  // on its own (the installer re-points the ones it can).
  urlSchemeIntegration: () =>
    G.URLSchemeIntegration() as unknown as Promise<IntegrationStatus>,
  explorerMenuIntegration: () =>
    G.ExplorerMenuIntegration() as unknown as Promise<IntegrationStatus>,
  claudeDesktopRegister: () =>
    G.ClaudeDesktopRegister() as unknown as Promise<string>,
  requestAttention: () => G.RequestAttention(),
  clearAttention: () => G.ClearAttention(),
  // kind picks the switch under Settings -> Notifications (master switch
  // first): connect prompts, LLM approvals, session sharing, terminal
  // programs.
  sendPromptNotification: (kind: "prompt" | "llm" | "sharing" | "terminal", title: string, body: string) =>
    G.SendPromptNotification(kind, title, body),

  // ----- browser session sharing -----
  shareStart: (input: ShareStartInput) =>
    G.ShareStart(input as any) as unknown as Promise<ShareStartResult>,
  shareStop: (shareId: string) => G.ShareStop(shareId),
  shareUpdate: (shareId: string, input: ShareStartInput) =>
    G.ShareUpdate(shareId, input as any),
  shareKick: (shareId: string, remoteIp: string) => G.ShareKick(shareId, remoteIp),
  shareActive: () => G.ShareActive() as unknown as Promise<ShareStatus[]>,
  shareSetActiveTab: (shareId: string, index: number) => G.ShareSetActiveTab(shareId, index),
  shareInterfaces: () => G.ShareInterfaces() as unknown as Promise<ShareInterface[]>,
  shareFingerprint: () => G.ShareFingerprint() as unknown as Promise<ShareFingerprint>,
  shareRegenerateCert: () => G.ShareRegenerateCert() as unknown as Promise<ShareFingerprint>,
  shareApprovalRespond: (approvalId: string, decision: "allow" | "deny") =>
    G.ShareApprovalRespond(approvalId, decision),

  settingsGet: (key: string) => G.SettingsGet(key) as unknown as Promise<string>,
  settingsSet: (key: string, value: string) => G.SettingsSet(key, value),
  probeConnections: (ids: string[]) =>
    G.ProbeConnections(ids) as unknown as Promise<ProbeResult[]>,
  probeDynamicEntries: (folderId: string, entryIds: string[]) =>
    G.ProbeDynamicEntries({ folder_id: folderId, entry_ids: entryIds } as any) as unknown as Promise<DynamicProbeResult[]>,
  settingsDelete: (key: string) => G.SettingsDelete(key),

  sshRespondHostKey: (challengeId: string, accept: boolean, remember: boolean, hostname: string, port: number, keyType: string, keyB64: string, fingerprint: string) =>
    G.SshRespondHostKey(challengeId, accept, remember, hostname, port, keyType, keyB64, fingerprint),

  sshRespondAuthPrompt: (promptId: string, answers: string[], cancel: boolean) =>
    G.SshRespondAuthPrompt(promptId, answers, cancel),

  imagesGet: (id: string) =>
    G.ImagesGet(id) as unknown as Promise<{ mime: string; b64: string }>,

  rdmImport: (jsonText: string, rootFolderID?: string) =>
    G.RdmImport(jsonText, rootFolderID ?? "") as unknown as Promise<RdmImportSummary>,

  importFolderJump: (folderId: string) =>
    G.ImportFolderJump(folderId) as unknown as Promise<FolderJumpOffer | null>,
  importFolderJumpTake: (folderId: string, key: string) => G.ImportFolderJumpTake(folderId, key),
  sshConfigImport: (text: string, rootFolderID?: string) =>
    G.SshConfigImport(text, rootFolderID ?? "") as unknown as Promise<SshConfigImportSummary>,
  mobaXtermImport: (text: string, rootFolderID?: string) =>
    nn(G.MobaXtermImport(text, rootFolderID ?? "")) as Promise<MobaXtermImportSummary>,
  puttyRegImport: (text: string, rootFolderID?: string) =>
    nn(G.PuttyRegImport(text, rootFolderID ?? "")) as Promise<PuttyImportSummary>,
  superPuttyImport: (text: string, rootFolderID?: string) =>
    nn(G.SuperPuttyImport(text, rootFolderID ?? "")) as Promise<SuperPuttyImportSummary>,
  kafkaToolImport: (text: string, rootFolderID?: string) =>
    nn(G.KafkaToolImport(text, rootFolderID ?? "")) as Promise<KafkaToolImportSummary>,

  saveTextFile: (suggestedName: string, content: string) =>
    G.SaveTextFile(suggestedName, content) as unknown as Promise<string>,
  loadTextFile: (title: string) =>
    G.LoadTextFile(title) as unknown as Promise<{ path: string; content: string }>,
  exportSubtree: (req: {
    roots: string[];
    extra: string[];
    format: "toml" | "json";
    include_credentials: boolean;
    passphrase: string;
    strip_notes?: boolean;
    strip_tags?: boolean;
    strip_color?: boolean;
    strip_icon?: boolean;
    strip_local?: boolean;
    convert_auth_ref_to_inherit?: boolean;
  }) => G.ExportSubtree(req as any) as unknown as Promise<ExportSubtreeResult>,
  fetchArchiveURL: (url: string) =>
    G.FetchArchiveURL(url) as unknown as Promise<string>,
  registerURLScheme: () =>
    G.RegisterURLScheme() as unknown as Promise<void>,
  urlSchemeStatus: () =>
    G.URLSchemeStatus() as unknown as Promise<string>,
  explorerMenuRegister: () =>
    G.ExplorerMenuRegister() as unknown as Promise<void>,
  explorerMenuUnregister: () =>
    G.ExplorerMenuUnregister() as unknown as Promise<void>,
  explorerMenuStatus: () =>
    G.ExplorerMenuStatus() as unknown as Promise<string>,
  importArchive: (req: {
    text: string;
    conflict: "skip" | "rename" | "overwrite";
    dry_run: boolean;
    passphrase: string;
    target_folder_id?: string;
    link_existing_credentials?: boolean;
  }) => G.ImportArchive(req as any) as unknown as Promise<ImportSummary>,

  sftpList: (sessionId: string, remotePath: string) =>
    G.SftpList(sessionId, remotePath) as unknown as Promise<{
      path: string;
      entries: SftpEntry[];
      /** SSH login name on the target; "" when unknown. */
      user: string;
    }>,
  sftpStat: (sessionId: string, remotePath: string) =>
    G.SftpStat(sessionId, remotePath) as unknown as Promise<SftpEntry>,
  sftpMkdir: (sessionId: string, remotePath: string) =>
    G.SftpMkdir(sessionId, remotePath),
  sftpRemove: (sessionId: string, remotePath: string) =>
    G.SftpRemove(sessionId, remotePath),
  sftpRename: (sessionId: string, oldPath: string, newPath: string) =>
    G.SftpRename(sessionId, oldPath, newPath),
  sftpReadPreview: (sessionId: string, remotePath: string, maxBytes: number) =>
    G.SftpReadPreview(sessionId, remotePath, maxBytes) as unknown as Promise<{
      b64: string;
      truncated: boolean;
      size: number;
      mod_time: number;
    }>,
  /** Saves edited contents back. expectedModTime is the mod_time the file
   *  was read at; the backend refuses the write if it no longer matches. */
  sftpWriteFile: (
    sessionId: string,
    remotePath: string,
    b64: string,
    expectedModTime: number,
  ) => G.SftpWriteFile(sessionId, remotePath, b64, expectedModTime),
  sftpPickDownloadDest: (suggestedName: string) =>
    G.SftpPickDownloadDest(suggestedName) as unknown as Promise<string>,
  sftpPickUploadSource: () =>
    G.SftpPickUploadSource() as unknown as Promise<string>,
  sftpStartDownload: (sessionId: string, remotePath: string, localPath: string) =>
    G.SftpStartDownload(sessionId, remotePath, localPath) as unknown as Promise<string>,
  sftpStartUpload: (sessionId: string, localPath: string, remotePath: string) =>
    G.SftpStartUpload(sessionId, localPath, remotePath) as unknown as Promise<string>,
  sftpStartDownloadDir: (sessionId: string, remoteRoot: string, localRoot: string) =>
    G.SftpStartDownloadDir(sessionId, remoteRoot, localRoot) as unknown as Promise<string>,
  sftpStartUploadDir: (sessionId: string, localRoot: string, remoteRoot: string) =>
    G.SftpStartUploadDir(sessionId, localRoot, remoteRoot) as unknown as Promise<string>,
  /** The way to a connection step by step, with what is saved. */
  connectionCheck: (connectionId: string, runId: string) => G.ConnectionCheck(connectionId, runId) as unknown as Promise<CheckStep[]>,
  /** As one of many: an unknown host key ends it instead of asking. */
  connectionCheckOfMany: (connectionId: string, runId: string) =>
    nn(G.ConnectionCheckOfMany(connectionId, runId)) as unknown as Promise<{ steps: CheckStep[]; new_key?: NewHostKey | null }>,
  knownHostsList: () => G.KnownHostsList() as unknown as Promise<KnownHost[]>,
  /** How many went: a key that was replaced since it was listed stays. */
  knownHostsForget: (hosts: KnownHost[]) => G.KnownHostsForget(hosts as any) as unknown as Promise<number>,
  hostKeysTrust: (ids: string[]) => G.HostKeysTrust(ids),
  connectionCheckCancel: (runId: string) => G.ConnectionCheckCancel(runId),
  /** Files and folders of one session's server into a directory of another's. */
  sftpStartCopy: (fromSessionId: string, paths: string[], toSessionId: string, toDir: string, replace: string[]) =>
    G.SftpStartCopy(fromSessionId, paths, toSessionId, toDir, replace) as unknown as Promise<string>,
  sftpPickUploadDirSource: () =>
    G.SftpPickUploadDirSource() as unknown as Promise<string>,
  sftpPickDownloadDirDest: () =>
    G.SftpPickDownloadDirDest() as unknown as Promise<string>,
  /** How a transfer ended, null while it runs. */
  sftpTransferResult: (transferId: string) => G.SftpTransferResult(transferId) as unknown as Promise<SftpTransferProgress | null>,
  sftpCancelTransfer: (transferId: string) => G.SftpCancelTransfer(transferId),
};

/** A command run in a terminal session: `cum` is the output byte count when
 *  Enter was sent, `at` Unix milliseconds. See internal/cmdmarks. */
export interface CommandMark {
  cum: number;
  at: number;
}

export interface SftpEntry {
  name: string;
  path: string;
  is_dir: boolean;
  is_link: boolean;
  size: number;
  mode: number;
  mode_str: string;
  mod_time: number;
  target?: string;
  /** Numeric owner / group from the SFTP attrs; -1 when the server did
   *  not report them. SFTP has no name lookup, so ids are all we get. */
  uid: number;
  gid: number;
  /** Resolved from the host's /etc/passwd and /etc/group. Absent when the
   *  id is not in those files (LDAP/SSSD accounts) - fall back to the id. */
  owner?: string;
  group?: string;
}

/** One step of "Check connection" (app_connection_check.go). */
export interface CheckStep {
  kind: "network" | "jump" | "target";
  name: string;
  address: string;
  state: "waiting" | "running" | "ok" | "failed" | "reached" | "more" | "unused" | "open";
  error?: string;
  // The credential a jump host without a login takes from the host behind it.
  borrowed?: string;
  ms: number;
}

export interface SftpTransferProgress {
  transfer_id: string;
  bytes: number;
  total: number;
  done: boolean;
  err?: string;
  // Recursive transfer extras (zero for single-file transfers).
  files_done?: number;
  files_total?: number;
  current_path?: string;
  /** What a finished copy to another server could not do as asked. */
  notes?: string[];
}

export interface ExportSubtreeResult {
  format: string;
  body: string;
  bytes: number;
}

export interface ImportSummary {
  folders_created: string[];
  folders_updated: string[];
  folders_skipped: string[];
  conns_created: string[];
  conns_updated: string[];
  conns_skipped: string[];
  creds_created: string[];
  creds_skipped: string[];
  creds_linked?: string[];
  creds_not_linked?: string[];
  host_changes?: string[];
  target_inherits_creds?: boolean;
  jump_hosts_linked?: string[];
  jump_hosts_not_linked?: string[];
  secrets_imported: number;
  conn_passwords_imported: number;
  images_imported: number;
  warnings: string[];
}

/** A setting an import left out, and the connections that had it (none: it
 *  belongs to the file as a whole). */
export interface NotCarried {
  what: string;
  hosts: string[];
  /** Nothing to act on. */
  minor: boolean;
}

/** A key file named by an imported ssh config and who signs in with it. */
export interface IdentityKey {
  path: string;
  connection_ids: string[];
  hosts: string[];
}

/** A jump host that connections of a folder have each on their own, which the
 *  folder could give them. */
export interface FolderJumpOffer {
  folder_id: string;
  folder_name: string;
  jump: string;
  count: number;
  hosts: string[]; // the names of these
  keep: number; // others, which go on without one
  key: string;
}

export interface SshConfigImportSummary {
  connections_created: number;
  connections_skipped: number;
  aliases_merged: number;
  jump_linked: number;
  jump_existing: string[];
  jump_unresolved: NotCarried[];
  forwards_created: number;
  not_carried: NotCarried[];
  /** Values left out because the target folder gives the same. */
  from_folder: NotCarried[];
  /** Values set on the connections, with the connections. */
  own_values: NotCarried[];
  identity_files_noted: number;
  identity_keys: IdentityKey[];
  warnings: string[];
}

export interface MobaXtermImportSummary {
  folders_created: number;
  connections_created: number;
  connections_skipped: number;
  skipped_non_ssh: number;
  warnings: string[];
}

export interface PuttyImportSummary {
  connections_created: number;
  connections_skipped: number;
  skipped_non_ssh: number;
  jump_linked: number;
  forwards_created: number;
  key_files_noted: number;
  not_carried: NotCarried[];
  /** Values left out because the target folder gives the same. */
  from_folder: NotCarried[];
  /** Values set on the connections, with the connections. */
  own_values: NotCarried[];
  warnings: string[];
}

// SuperPuTTY rebuilds a folder tree, so it carries folders_created (unlike the
// flat PuTTY-reg summary). Same shape as the MobaXterm summary.
export interface SuperPuttyImportSummary {
  folders_created: number;
  connections_created: number;
  connections_skipped: number;
  skipped_non_ssh: number;
  warnings: string[];
}

export interface RdmImportSummary {
  folders_created: number;
  connections_created: number;
  images_stored: number;
  jump_resolved: number;
  jump_unresolved: number;
  skipped_non_ssh: number;
  credentials_created: number;
  credentials_need_secret: number;
  unresolved_jumps: string[];
  unresolved_creds: string[];
  needs_attention: RdmAttentionItem[];
  warnings: string[];
}

export interface RdmAttentionItem {
  name: string;
  hostname: string;
  // "external-cred-ref" | "private-key-file" | "inline-username"
  reason: string;
  detail?: string;
}

export interface ProxyBookmark {
  name: string;
  url: string;
  /** Shown as a row under its connection in the connection tree. */
  in_tree?: boolean;
}

/** A host key accepted with "Trust & remember". added_at is in unix seconds. */
export interface KnownHost { hostname: string; port: number; key_type: string; fingerprint: string; added_at: number }
export interface NewHostKey { id: string; hostname: string; port: number; key_type: string; fingerprint: string }

export interface Snippet {
  id: string;
  connection_id?: string | null;
  name: string;
  body: string;
  tags: string[];
  use_count: number;
  last_used_at?: number | null;
  created_at: number;
  updated_at: number;
  /** The servers the command is run on; absent = the command only. */
  targets?: SnippetTargets | null;
}

export interface SnippetTargets {
  items: SnippetTarget[];
  timeout_seconds?: number;
}

/** A connection, a host of an inventory folder (folder_id + external_id), or
 *  everything in a folder (folder_id alone). */
export interface SnippetTarget {
  connection_id?: string;
  folder_id?: string;
  external_id?: string;
  name: string;
}

export interface SnippetInput {
  connection_id?: string | null;
  name: string;
  body: string;
  tags: string[];
  /** Absent leaves the stored servers, no items removes them. */
  targets?: SnippetTargets;
}

/** A session row under a connection: a tmux session on the server
 *  (persistent), or a plain shell opened with the row's own settings. */
export interface TerminalSession {
  id: string;
  connection_id: string;
  name: string;
  sort_order: number;
  created_at: number;
  updated_at: number;
  persistent: boolean;
  /** Absent = the connection's; become_user "" = no switch for this row. */
  become_user?: string | null;
  become_method?: string | null;
  become_auth_ref?: string | null;
  start_dir: string;
  command: string;
  /** A built-in icon and palette colour ("" = the type icon). */
  icon_name?: string;
  icon_color?: string;
  /** An uploaded image instead ("" = none). */
  icon_image_id?: string;
}

export interface TerminalSessionInput {
  name: string;
  persistent: boolean;
  become_user?: string;
  become_method?: string;
  become_auth_ref?: string;
  start_dir: string;
  command: string;
  icon_name?: string;
  icon_color?: string;
  icon_image_id?: string;
}

export type TerminalSessionStateName = "here" | "attached" | "running" | "absent";

export interface TerminalSessionsStatus {
  states: { id: string; state: TerminalSessionStateName; activity?: number }[];
  /** Sessions on the server that have no row (names without the prefix). */
  extra: string[];
}

export interface TcpdumpProbeResult {
  root_user: boolean;
  sudo_no_pwd: boolean;
  has_candidate_password: boolean;
  // Which capture binaries the remote has. The engine picker is only shown
  // when BOTH exist - with one engine there is nothing to pick, and a picker
  // defaulting to the missing one just fails the capture.
  tshark_available?: boolean;
  tcpdump_available?: boolean;
}

export interface TcpdumpStartInput {
  session_id: string;
  iface: string;
  bpf_filter: string;
  max_count: number;
  // engine selects the capture backend: "tcpdump" (default) or "tshark".
  engine?: string;
  root_user: boolean;
  sudo_no_pwd: boolean;
  use_saved_password: boolean;
  verbose: boolean;
  // insights enables the live network-health analyzer (routing /
  // wrong-interface anomalies). Independent of verbose.
  insights?: boolean;
  // port_overrides maps a non-standard port (string key) to a
  // protocol name so the decoder treats that port as the named
  // proto. Empty / omitted = built-in port table only.
  port_overrides?: Record<string, string>;
}

// Insight is a single network-health finding emitted live during a
// capture via the `tcpdump_insight:<dumpId>` event.
export interface Insight {
  kind: string;
  severity: "error" | "warn" | "info";
  title: string;
  detail: string;
  flow_key: string;
  src_ip: string;
  dst_ip: string;
  suggest_route_check: boolean;
}

// RouteResult is one `ip route get` answer: the egress interface and
// source IP the kernel would actually use to reach a peer.
export interface RouteResult {
  dst: string;
  from: string;
  dev: string;
  src: string;
  via: string;
  raw: string;
  error?: string;
}

export interface TcpdumpRouteQuery {
  dst: string;
  from: string;
}

// One packet as the backend ships it (header line + parse + optional
// decode + the monotonic seq used for snapshot dedupe).
export interface TcpdumpPacket {
  raw: string;
  timestamp: string;
  proto: string;
  src_ip: string;
  src_port: number;
  dst_ip: string;
  dst_port: number;
  length: number;
  info: string;
  flow_key: string;
  decoded?: { type: string; summary: string; fields: Record<string, string> };
  seq: number;
}

export interface TcpdumpSnapshotResult {
  packets: TcpdumpPacket[];
  cum: number;
}

// Describes a capture already running for a session (returned to a
// window attaching after a detach). dump_id is "" when none is running.
export interface TcpdumpActiveInfo {
  dump_id: string;
  iface: string;
  bpf_filter: string;
  verbose: boolean;
  insights: boolean;
  continuous: boolean;
  max_count: number;
}

export interface ProbeResult {
  connection_id: string;
  state: "up" | "down" | "unknown";
}

export interface DynamicProbeResult {
  entry_id: string;
  state: "up" | "down" | "unknown";
}

export interface LogTailStartInput {
  session_id: string;
  kind: "journal" | "file" | "container" | "compose";
  unit: string;
  path: string;
  lines: number;
  engine: string;
  container: string;
  project: string;
  root_user: boolean;
  sudo_no_pwd: boolean;
  use_saved_password: boolean;
}

export interface ContainerInfo {
  name: string;
  image: string;
  status: string;
}

export interface ContainerProbeResult {
  engine: string;
  available: boolean;
  // needs_sudo: the engine is installed but the login user cannot reach the
  // daemon directly (the usual "not in the docker group" host), so the
  // listing and the tail both run elevated.
  needs_sudo?: boolean;
  // denied: installed, but reachable neither directly nor via sudo. The UI
  // must say so rather than show an empty picker.
  denied?: boolean;
  // reason: the daemon's own refusal text - it names the fix better than we
  // could.
  reason?: string;
}

export interface LogTailLine {
  text: string;
  seq: number;
}

export interface LogTailSnapshotResult {
  lines: LogTailLine[];
  cum: number;
  // The last lifecycle event, for a window that was not there to hear it.
  event: string;
  msg: string;
}

// A log tail already running for a session. tail_id is "" when none.
export interface LogTailActiveInfo {
  tail_id: string;
  kind: string;
  unit: string;
  path: string;
  engine: string;
  container: string;
  project: string;
}

export interface RecordingState {
  session_id: string;
  recording: boolean;
  path: string;
}

export interface SyncConfig {
  url: string;
  username: string;
  has_password: boolean;
  has_passphrase: boolean;
  generation: number;
  last_sync_at: number;
  device: string;
  auto: boolean;
  auto_apply: boolean;
  check_minutes: number;
  transport: string;
  sftp_host: string;
  sftp_port: number;
  sftp_user: string;
  sftp_dir: string;
  sftp_auth_mode: string;
  sftp_cred_id: string;
  sftp_cred_name: string;
  sftp_has_password: boolean;
  sftp_has_key: boolean;
  dropbox_app_key: string;
  dropbox_folder: string;
  has_dropbox_token: boolean;
  onedrive_client_id: string;
  onedrive_account_type: string;
  has_onedrive_token: boolean;
  gdrive_client_id: string;
  has_gdrive_secret: boolean;
  has_gdrive_token: boolean;
}

export interface SyncSftpConfigInput {
  host: string;
  port: number;
  user: string;
  dir: string;
  auth_mode: string;
  cred_id: string;
  inline_password: string;
  inline_key_pem: string;
  inline_key_passphrase: string;
  passphrase: string;
}

export interface SyncStatusResult {
  state: "empty" | "in_sync" | "remote_ahead" | "remote_behind";
  local_generation: number;
  remote_generation: number;
  remote_device: string;
  remote_updated_at: string;
  snapshot_size: number;
  local_dirty: boolean;
}

export interface OpksshCertStatus {
  vault_locked: boolean;
  has_cert: boolean;
  issued_at: number;
  valid_before: number;
  renew_at: number;
}

export interface RecordingFileInfo {
  name: string;
  path: string;
  size: number;
  mod_time: number;
  title: string;
  width: number;
  height: number;
  duration: number;
}

export interface HttpHeader {
  name: string;
  value: string;
}

export interface HttpRequest {
  method: string;
  url: string;
  headers: HttpHeader[];
  body: string;
  tls_skip_verify: boolean;
  socks_addr: string;
  timeout_seconds: number;
}

export interface HttpResponse {
  status: string;
  status_code: number;
  headers: HttpHeader[];
  body: string;
  truncated: boolean;
  duration_ms: number;
}

export interface BatchExecInput {
  connection_ids: string[];
  command: string;
  timeout_seconds: number;
  /** Values in the command that the audit log must not keep. */
  secrets?: string[];
}

export interface BatchHostResult {
  connection_id: string;
  hostname: string;
  name: string;
  state: "ok" | "error" | "skipped";
  stdout: string;
  stderr: string;
  exit_code: number;
  duration_ms: number;
  error?: string;
  // The server took no login: what was tried, as at the password prompt.
  refused?: { user: string; connection_id?: string; jump?: string; refused_key?: string; refused_key_id?: string; refused_password?: boolean };
}

export interface AppVersionInfo {
  name: string;
  version: string;
  commit: string;
  schema_version: number;
}

export interface ProfileStats {
  connections: number;
  vnc_enabled: number;
  folders: number;
  catalog_connections: number;
  catalog_folders: number;
  dynamic_folders: number;
  forwards: number;
  bookmarks: number;
  credentials: number;
  dynamic_hosts: number;
  dynamic_vms: number;
  dynamic_lxc: number;
  dynamic_servers: number;
}

export interface BackupCreateResult {
  path: string;
}

export interface BackupInfo {
  path: string;
  filename: string;
  size: number;
  created_at: string;
}

export interface AutoBackupPrefs {
  enabled: boolean;
  keep_last: number;
}

export interface AboutInfo {
  commit_date: string;
  go_version: string;
  os: string;
  os_name: string;
  engine: string;
  components: Array<{ name: string; module?: string; version: string }>;
  plugins: Array<{ name: string; installed: boolean; version?: string; engine_version?: string }>;
  data_dir: string;
  log_dir: string;
}

export interface Workspace {
  id: string;
  name: string;
  layout_json: string;
  last_opened_at?: number | null;
  created_at: number;
  updated_at: number;
}

export interface PortForward {
  id: string;
  connection_id: string;
  kind: "local" | "remote" | "dynamic";
  local_addr: string | null;
  local_port: number | null;
  remote_host: string | null;
  remote_port: number | null;
  auto_start: boolean;
  description: string;
  bookmarks: ProxyBookmark[];
  // On a catalog forward: the bookmarks the catalog record shares (read
  // only; the user's own are `bookmarks`).
  catalog_bookmarks?: ProxyBookmark[];
  /** "" | "system" | "isolated" | "persistent" - how a bookmark on this
   *  forward opens a browser. "" takes the per-kind default: the user's
   *  own browser for a local forward, an isolated profile for SOCKS. */
  browser_mode: string;
  /** A disabled forward starts neither automatically nor by hand. */
  disabled?: boolean;
  // Catalog origin (shared connection catalog): set on rows a catalog
  // owns; catalog_id alone marks a catalog's root folder. See catalog.ts.
  catalog_id?: string;
  remote_uuid?: string;
  remote_rev?: number;
  catalog_state?: string; // "" in the catalog, "removed" when it left with local data
}

export interface DiskPart {
  mount: string;
  fs: string;
  size_kb: number;
  used_kb: number;
  avail_kb: number;
  used_pct: number;
  inode_pct: number; // -1 when the fs reports no inodes
}

export interface ProcInfo {
  pid: number;
  user: string;
  cpu: number;
  mem: number;
  command: string;
}

export interface UnitInfo {
  unit: string;
  load: string;
  active: string;
  sub: string;
  description: string;
}

export interface HostFacts {
  cpu_cores: number;
  cpu_model: string;
  mem_kb: number;
  swap_kb: number;
  disks: { mount: string; size_kb: number; used_pct?: number; network?: boolean }[] | null;
  inodes?: { mount: string; pct: number }[] | null;
  virt: string;
  os: string;
  kernel: string;
  uptime_sec: number;
  timesync: string;
  updates: number;  // -1 unknown
  security: number; // -1 unknown
  reboot: string;   // yes | no | unknown | ""
  failed: number;   // -1 unknown
  failed_units?: string[] | null;
  container_access?: string;  // ok | noaccess | none | "" (not collected)
  container_engine?: string;
  containers?: FactsContainer[] | null;
  last_patch?: number;      // unix seconds, 0 unknown
  kernel_latest?: string;
  kernel_pending?: string;  // yes | no | unknown | ""
  kernel_latest_at?: number; // unix seconds the newest kernel was installed, 0 unknown
  reboots_30d?: number;     // -1 unknown
  ips: string[] | null;
  gateway: string;
  dns: string[] | null;
  ports: number[] | null;
  custom: string;
}

export interface FactsContainer {
  name: string;
  state: string;
  health: string;
  exit_code: number;
  restarts: number;
  started_at: number;
  image: string;
  project: string;
}
export interface FactInfo { key: string; label: string; group: string; }
export interface FactPresetInfo { key: string; label: string; facts: string[]; }
export interface ReportSettingsWire {
  expectedUnits: string[];
  diskWarn: number;
  diskBad: number;
  securityGraceDays: number;
  rebootGraceDays: number;
  staleDays: number;
  expectedContainers: string[];
  containerRestartDays: number;
}
export interface FactsCatalog {
  facts: FactInfo[];
  presets: FactPresetInfo[];
  report_defaults: ReportSettingsWire;
  history_max: number;
}
export interface FactsRunStored {
  at: number;
  facts: string[];
  results: FactsHostResult[];
}

export interface FactsHostResult {
  connection_id: string;
  name: string;
  hostname: string;
  state: "ok" | "error" | "skipped";
  error?: string;
  facts: HostFacts;
}

export interface TLSCertResult {
  connection_id: string;
  name: string;
  hostname: string;
  port: number;
  state: "ok" | "error" | "skipped";
  error?: string;
  subject: string;
  issuer: string;
  not_after: number;
  days_left: number;
  trusted: boolean;
  trust_error?: string;
}

export interface FileReadResult {
  connection_id: string;
  name: string;
  hostname: string;
  state: "ok" | "error" | "skipped";
  error?: string;
  content: string;
  sha256: string;
  truncated: boolean;
}

export interface FleetUploadOptions {
  local_path: string;
  remote_dir: string;
  existing: "skip" | "overwrite" | "changed";
  mode: string;
}

export interface FleetDownloadOptions {
  remote_path: string;
  local_dir: string;
  skip_compressed: boolean;
}

export interface FleetTransferHost {
  connection_id: string;
  name: string;
  hostname: string;
  state: "queued" | "connecting" | "transferring" | "done" | "error" | "cancelled";
  target?: string;
  files_done: number;
  files_total: number;
  files_skipped: number;
  unreadable: number;
  bytes: number;
  total: number;
  current?: string;
  error?: string;
  duration_ms: number;
}

export interface FleetTransferEvent {
  host?: FleetTransferHost;
  done?: boolean;
  results?: FleetTransferHost[];
}

export interface CopyKeyResult {
  connection_id: string;
  name: string;
  hostname: string;
  user: string;
  result: "present" | "added" | "would_add" | "skipped_root" | "error";
  error?: string;
}

export interface DirUsage {
  path: string;
  size_kb: number;
}

export interface DiskTopResult {
  dirs: DirUsage[] | null;
  partial: boolean;
  timed_out?: boolean;
  reason: string;
}

export interface ServerStats {
  ok: boolean;
  load1: number;
  load5: number;
  load15: number;
  mem_used_pct: number;   // 0..100, -1 if unknown
  disk_used_pct: number;  // 0..100 for /, -1 if unknown
  users: number;          // -1 if unknown
  // Detail fields for the System status popup. Zero / empty / null when unknown.
  hostname: string;
  kernel: string;
  uptime_sec: number;
  ncpu: number;
  mem_total_kb: number;
  mem_avail_kb: number;
  swap_total_kb: number;
  swap_free_kb: number;
  user_names: string[] | null;
  partitions: DiskPart[] | null;
  // Local shells: CPU busy % where there is no load average (Windows), -1
  // elsewhere; shell names it for the status bar ("WSL Ubuntu-24.04").
  cpu_pct: number;
  shell?: string;
  failed_units: number; // -1 where there is no systemd
  failed_unit_names?: string[] | null;
}

export interface GiveInternetResult {
  forward_id: string;
  remote_port: number;
  export_command: string;
}

export type McpGrantLevel = "read" | "read-run" | "read-run-yolo";
// "run-session": run, and let the saved sudo password be used until the
// session ends.
export type McpDecision = "run" | "run-session" | "type" | "deny";

// ----- browser session sharing -----

export type ShareLevel = "read" | "control";

export interface ShareStartInput {
  bind_ip: string;
  port: number;
  level: ShareLevel;
  scrollback: boolean;
  active_tab: number;
  tabs_blob: string; // projected {tabs:[...]} JSON, sessionIds -> guest slots
  sessions: { slot: string; real_id: string; name: string }[];
}

export interface ShareFingerprint {
  Hex: string;
  Short: string;
  Words: string;
}

export interface ShareStartResult {
  share_id: string;
  url: string;
  bind: string;
  fingerprint: ShareFingerprint;
  regenerated: boolean;
}

export interface ShareInterface {
  name: string;
  ip: string;
}

export interface ShareGuest {
  remote_ip: string;
  joined_at: number;
  level: string;
}

export interface ShareStatus {
  share_id: string;
  level: string;
  bind: string;
  guests: ShareGuest[];
}

// Payload of the "share_approval_request" event.
export interface ShareApprovalRequest {
  approval_id: string;
  share_id: string;
  remote_ip: string;
  join_code: string; // this connection's words; the guest reads them out
  fingerprint: string; // certificate words
  level: string;
  tabs: string[];
}

export interface McpGrantInfo {
  session_id: string;
  name: string;
  hostname: string;
  level: McpGrantLevel;
  // "ssh" or "kafka" (a shared Kafka tab; hostname is then its brokers).
  kind?: string;
}

// One recorded LLM action (event: "mcp_activity" for live, McpActivityList for
// history). Output is capped server-side.
export interface McpActivity {
  seq: number;
  ts: number;
  session_id: string;
  session: string;
  kind: "run" | "type" | "connect" | "read" | "file" | "db" | "kafka" | "facts";
  command: string;
  output?: string;
  exit?: "ok" | "error" | "";
  gate: "auto" | "approved" | "denied" | "yolo" | "n/a" | "";
  // The LLM's own account of the call, as the approval prompt showed it (not verified).
  explanation?: string;
  // What ssh-tool found in the command itself, as the approval prompt listed it.
  risks?: string[];
  // The login's saved password opened sudo for it.
  sudo_password?: boolean;
}

// A desktop registration and whether it is still valid. stale means the
// stored path is readable and is NOT this binary; a path that cannot be
// read leaves it false, since "cannot tell" is not "wrong".
export type IntegrationStatus = {
  registered: boolean;
  detail: string;
  target: string;
  stale: boolean;
};

// Claude Desktop MCP registration status (ClaudeDesktopStatus).
export interface ClaudeDesktopInfo {
  supported: boolean;  // false where Claude Desktop doesn't ship
  path: string;        // absolute path of claude_desktop_config.json
  exists: boolean;
  parseable: boolean;  // true when absent - we would create it
  registered: boolean;
  stale: boolean;      // registered, but pointing at a different binary
  exe_path: string;
}

// Event payload for the approval modal (event: "mcp_approval_request").
export interface McpApprovalRequest {
  approval_id: string;
  session_id: string;
  session_name: string;
  kind: "run" | "type" | "connect" | "file";
  command: string;
  /** The LLM's own account of the command: shown as unverified. */
  explanation?: string;
  /** What ssh-tool itself spotted in the command. */
  risks?: string[];
}

export interface PortCheckResult {
  in_use: boolean;
  reserved: boolean;
  holder?: string;
  saved_on?: string[];
}

export interface ForwardStatus {
  id: string;
  kind: "local" | "remote" | "dynamic" | "reverse-proxy";
  session_id: string;
  local_addr: string;
  local_port: number;
  remote_host?: string;
  remote_port?: number;
  state: "stopped" | "listening" | "error";
  error?: string;
  bytes_in: number;
  bytes_out: number;
  started_at: number;
  moved_from?: number;
}

// A running forward with whose it is and the way it takes (network profile,
// jump hosts, the connection).
export interface ActiveForward extends ForwardStatus {
  connection_id: string;
  name: string;
  description: string;
  route: string[];
  tunnel: boolean;
}

export type TunnelState = "stopped" | "connecting" | "connected" | "reconnecting" | "error";

export interface TunnelForwardInfo {
  id: string;
  kind: "local" | "remote" | "dynamic";
  local_addr: string;
  local_port: number;
  remote_host: string;
  remote_port: number;
  description: string;
  auto_start: boolean;
  // Live listener state, "" while the forward is not running.
  state: "" | "listening" | "stopped" | "error";
  error?: string;
  // Stopped by the user in the running tunnel: down on purpose.
  hand_stopped?: boolean;
  bytes_in: number;
  bytes_out: number;
}

export interface BrowserProxy { profile_id: string; name: string; port: number; active: number }

export interface TunnelInfo {
  connection_id: string;
  name: string;
  hostname: string;
  folder_path: string;
  autostart: boolean;
  state: TunnelState;
  session_id?: string;
  error?: string;
  since: number;
  attempt: number;
  next_retry: number;
  forwards: TunnelForwardInfo[];
  // Connected, but a forward that should listen does not.
  degraded: boolean;
  // Numbers the current start (0 = stopped); by_hand: the user asked for
  // that start, so the window that asked reports its outcome.
  gen: number;
  by_hand: boolean;
  // Not a tunnel connection: some of its forwards run without a terminal.
  single?: boolean;
  // The connection is disabled: listed, but the tunnel cannot start.
  disabled?: boolean;
  // What a running tunnel passes on its way: the VPN, the jump hosts.
  route?: string[];
}

export interface ForwardCreateInput {
  connection_id: string;
  kind: "local" | "remote" | "dynamic";
  local_addr?: string;
  local_port?: number;
  remote_host?: string;
  remote_port?: number;
  auto_start: boolean;
  description: string;
}

export interface ForwardUpdateInput {
  id: string;
  local_addr?: string;
  clear_local_addr?: boolean;
  local_port?: number;
  clear_local_port?: boolean;
  remote_host?: string;
  clear_remote_host?: boolean;
  remote_port?: number;
  clear_remote_port?: boolean;
  auto_start?: boolean;
  description?: string;
  /** "" | "system" | "isolated" | "persistent"; omit to leave unchanged. */
  browser_mode?: string;
}
