// Central lucide icon mapping. Use this rather than importing
// individual icon components at every call site - keeps the swap
// surface tiny if we ever rename a kind or change icon families.
//
// Components are re-exported so consumers can either:
//   import { IconFolder } from "./iconMap"
// or:
//   import { credentialKindIcon } from "./iconMap"
//   const C = credentialKindIcon(kind);  // returns the component

import Folder from "@lucide/svelte/icons/folder";
import Save from "@lucide/svelte/icons/save";
import Zap from "@lucide/svelte/icons/zap";
import Layers from "@lucide/svelte/icons/layers";
import FolderPlus from "@lucide/svelte/icons/folder-plus";
import Server from "@lucide/svelte/icons/server";
import Info from "@lucide/svelte/icons/info";
import WrapText from "@lucide/svelte/icons/wrap-text";
import Monitor from "@lucide/svelte/icons/monitor";
import Key from "@lucide/svelte/icons/key";
import KeyRound from "@lucide/svelte/icons/key-round";
import Upload from "@lucide/svelte/icons/upload";
import Minus from "@lucide/svelte/icons/minus";
import KeySquare from "@lucide/svelte/icons/key-square";
import Lock from "@lucide/svelte/icons/lock";
import Plus from "@lucide/svelte/icons/plus";
import FilePlus from "@lucide/svelte/icons/file-plus";
import X from "@lucide/svelte/icons/x";
import Check from "@lucide/svelte/icons/check";
import RotateCw from "@lucide/svelte/icons/rotate-cw";
import RefreshCw from "@lucide/svelte/icons/refresh-cw";
import Trash from "@lucide/svelte/icons/trash";
import History from "@lucide/svelte/icons/history";
import Star from "@lucide/svelte/icons/star";
import Link from "@lucide/svelte/icons/link";
import FileText from "@lucide/svelte/icons/file-text";
import Terminal from "@lucide/svelte/icons/terminal";
import ChevronRight from "@lucide/svelte/icons/chevron-right";
import ChevronDown from "@lucide/svelte/icons/chevron-down";
import ArrowUp from "@lucide/svelte/icons/arrow-up";
import ArrowDown from "@lucide/svelte/icons/arrow-down";
import ArrowLeft from "@lucide/svelte/icons/arrow-left";
import ChevronsUpDown from "@lucide/svelte/icons/chevrons-up-down";
import ChevronsDownUp from "@lucide/svelte/icons/chevrons-down-up";
import User from "@lucide/svelte/icons/user";
import Clipboard from "@lucide/svelte/icons/clipboard";
import ClipboardCopy from "@lucide/svelte/icons/clipboard-copy";
import Eye from "@lucide/svelte/icons/eye";
import EyeOff from "@lucide/svelte/icons/eye-off";
import Download from "@lucide/svelte/icons/download";
import Copy from "@lucide/svelte/icons/copy";
import Pencil from "@lucide/svelte/icons/pencil";
import FolderInput from "@lucide/svelte/icons/folder-input";

export {
  Folder as IconFolder,
  Zap as IconAction,
  Layers as IconWorkspace,
  FolderPlus as IconFolderPlus,
  Server as IconHost,
  Info as IconInfo,
  WrapText as IconWrap,
  Monitor as IconMonitor,
  Key as IconKey,
  KeyRound as IconKeyRound,
  Upload as IconUpload,
  Minus as IconMinus,
  KeySquare as IconKeySquare,
  Lock as IconLock,
  Plus as IconPlus,
  FilePlus as IconFilePlus,
  X as IconX,
  Check as IconCheck,
  RotateCw as IconRotateCw,
  RefreshCw as IconRefresh,
  Trash as IconTrash,
  Download as IconDownload,
  Save as IconSave,
  Copy as IconCopy,
  Pencil as IconPencil,
  FolderInput as IconMoveToFolder,
  History as IconHistory,
  Star as IconStar,
  Link as IconLink,
  FileText as IconFile,
  Terminal as IconTerminal,
  ChevronRight as IconChevronRight,
  ChevronDown as IconChevronDown,
  ArrowUp as IconArrowUp,
  ArrowDown as IconArrowDown,
  ArrowLeft as IconArrowLeft,
  ChevronsUpDown as IconExpandAll,
  ChevronsDownUp as IconCollapseAll,
  User as IconUser,
  Clipboard as IconClipboard,
  ClipboardCopy as IconClipboardCopy,
  Eye as IconEye,
  EyeOff as IconEyeOff,
};

// Status icons
import LoaderCircle from "@lucide/svelte/icons/loader-circle";
import Radio from "@lucide/svelte/icons/radio";
import Settings from "@lucide/svelte/icons/settings";
import Globe from "@lucide/svelte/icons/globe";
import FileBadge from "@lucide/svelte/icons/file-badge";
import GlobeLock from "@lucide/svelte/icons/globe-lock";
import Activity from "@lucide/svelte/icons/activity";
import ChartNetwork from "@lucide/svelte/icons/chart-network";
import Search from "@lucide/svelte/icons/search";
import Cpu from "@lucide/svelte/icons/cpu";
import Bot from "@lucide/svelte/icons/bot";
import MemoryStick from "@lucide/svelte/icons/memory-stick";
import HardDrive from "@lucide/svelte/icons/hard-drive";
import Users from "@lucide/svelte/icons/users";
import Database from "@lucide/svelte/icons/database";
import ShieldIcon from "@lucide/svelte/icons/shield";
import LockKeyhole from "@lucide/svelte/icons/lock-keyhole";
export {
  LoaderCircle as IconLoading,
  Radio as IconBroadcast,
  Settings as IconSettings,
  Globe as IconGlobe,
  GlobeLock as IconVpn,
  Activity as IconActivity,
  ChartNetwork as IconGraph,
  Search as IconSearch,
  Cpu as IconCpu,
  Bot as IconBot,
  MemoryStick as IconMemory,
  HardDrive as IconDisk,
  Users as IconUsers,
  Database as IconDatabase,
};

// credentialIconFor picks the list/picker icon for a credential, accounting
// for the KeePass-backed case (kind is still password/key, but the secret
// lives in a .kdbx - show a database icon so it reads apart at a glance).
export function credentialIconFor(c: { kind: string; config?: Record<string, unknown> }) {
  if (c.config && c.config.keepass_ref) return Database;
  if (c.config && c.config.bitwarden_ref) return ShieldIcon;
  if (c.config && c.config.infisical_ref) return LockKeyhole;
  return credentialKindIcon(c.kind);
}

// Jump host marks in the tree.
import Waypoints from "@lucide/svelte/icons/waypoints";
import Route from "@lucide/svelte/icons/route";
export { Waypoints as IconBastion, Route as IconRouted };

// Split layout icons (separate so we can import lazily if needed)
import Columns2 from "@lucide/svelte/icons/columns-2";
import Rows2 from "@lucide/svelte/icons/rows-2";
export {
  Columns2 as IconSplitH,
  Rows2 as IconSplitV,
};

// Tunnel / forward icons.
import Cable from "@lucide/svelte/icons/cable";
import Play from "@lucide/svelte/icons/play";
import Square from "@lucide/svelte/icons/square";
import Pause from "@lucide/svelte/icons/pause";
import ExternalLink from "@lucide/svelte/icons/external-link";
import PictureInPicture from "@lucide/svelte/icons/picture-in-picture";
import Bookmark from "@lucide/svelte/icons/bookmark";
import Ban from "@lucide/svelte/icons/ban";
import Power from "@lucide/svelte/icons/power";
import Heart from "@lucide/svelte/icons/heart";
export {
  Heart as IconHeart,
  Bookmark as IconBookmark,
  Ban as IconDisable,
  Power as IconEnable,
  Cable as IconTunnel,
  Play as IconPlay,
  Square as IconStop,
  Pause as IconPause,
  ExternalLink as IconExternalLink,
  PictureInPicture as IconPopOut,
};

// Window buttons of the compact title bar (WindowControls.svelte).
export { Square as IconMaximize, Copy as IconRestore };

// Dynamic-inventory entry kinds. Host shares IconHost (server tower)
// with the rest of the app. VM uses Monitor (full machine). LXC
// container uses Box for the "lightweight container" connotation.
import Box from "@lucide/svelte/icons/box";
export {
  Box as IconContainer,
};

// dynamicEntryIcon returns the right icon component for a dynamic
// entry kind. Single source of truth so the tree, the Ctrl+K
// palette, the detail-pane header, and tab indicators all agree.
// "host" / "server" / anything we don't recognise → tower; the
// rest match the explicit kinds.
import type { Component } from "svelte";
export function dynamicEntryIcon(kind: string): Component {
  if (kind === "guest_vm") return Monitor as Component;
  if (kind === "guest_lxc") return Box as Component;
  // KindServer + KindHost + unknown fall through to the same tower
  // icon the rest of the app uses for plain hosts.
  return Server as Component;
}

// Map a credential kind ("password" | "key" | other) to its icon.
export function credentialKindIcon(kind: string) {
  switch (kind) {
    case "password":  return Lock;
    case "key":       return KeyRound;
    case "opkssh":    return KeySquare;
    case "api_token": return Globe;
    case "certificate": return FileBadge;
    default:          return Key;
  }
}

// Fleet tools (Gather facts, TLS, Compare, Copy key) and the pane Tools menu.
import Table from "@lucide/svelte/icons/table";
import ShieldCheck from "@lucide/svelte/icons/shield-check";
import TriangleAlert from "@lucide/svelte/icons/triangle-alert";
import GitCompare from "@lucide/svelte/icons/git-compare";
import Wrench from "@lucide/svelte/icons/wrench";
export {
  Table as IconTable,
  ShieldCheck as IconShieldCheck,
  TriangleAlert as IconAlertTriangle,
  GitCompare as IconCompare,
  Wrench as IconWrench,
};

// Kafka tab.
import Workflow from "@lucide/svelte/icons/workflow";
import Send from "@lucide/svelte/icons/send";
export { Workflow as IconKafka, Send as IconSend };

// Database tab.
import DatabaseZap from "@lucide/svelte/icons/database-zap";
import ScrollText from "@lucide/svelte/icons/scroll-text";
import Eye2 from "@lucide/svelte/icons/scan-eye";
import Hash from "@lucide/svelte/icons/hash";
export { DatabaseZap as IconDb, ScrollText as IconSql, Eye2 as IconView, Hash as IconHash };
// The start page (dashboard) - sidebar header button.
import House from "@lucide/svelte/icons/house";
export { House as IconHome };
