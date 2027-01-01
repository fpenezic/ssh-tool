# Changelog

All notable changes to ssh-tool are documented here.
Format loosely follows [Keep a Changelog](https://keepachangelog.com/).
This project uses SemVer. Releases before 1.0.0 used a `0.x` prefix
while Wails v3 was a prerelease upstream.

---

## [Unreleased]

An LLM you share a session with can now run commands with sudo where sudo asks for a password: the app answers, and the password is not shown to the LLM. NetBird and Tailscale profiles can sign in through the browser. The host keys you accepted have a list of their own, and the audit log says what Run command ran on which server.

### LLM (MCP)

- **LLM may use sudo** on a connection or folder: when a command the LLM runs calls sudo, the app gives sudo the saved password (the Become password, or the connection's own). Off by default. You approve such a command, and the prompt says that the password will be used.
- On an auto-run (YOLO) session a sudo command that needs the password asks too. **Remember for this session** stops the question until the session disconnects.
- A sudo command that fails because nobody can type the password now tells the LLM why and what you can turn on, instead of only failing.

### VPN

- **Sign in in the browser** for NetBird and Tailscale (Headscale too): no setup key or auth key, your account's sign-in page opens once per computer and again when the sign-in ends. Keys still work, for machines nobody sits at. Needs the newest NetBird and Tailscale plugins (Settings > Network profiles > Plugins & proxy).
- The profile shows until when this computer is signed in. **Renew sign-in** extends it while the tunnel stays up, and the app tells you 15 minutes before it ends. **Sign out** removes the computer from the network.
- The profile syncs, the sign-in does not: each computer signs in itself and is a device of its own.

### Security

- **Settings > Known hosts** lists the host keys you accepted, with the connections that use each one. **Forget** removes a key, for a server that was reinstalled or a key accepted by mistake; the next connect asks again.
- **Run command** is in the audit log (`command.run`): one entry per server with the command, the user and the exit code or the error. The output is not kept, and neither is the value you fill in for a placeholder named like a password, token or key.

### Files and terminals

- **Copy to server** and the **Broadcast manager** show the folder next to each server, and the question before a copy replaces files names it too, so servers of the same name can be told apart.
- Esc closes the Broadcast manager.

### Fixes

- The password saved at an inventory host's login prompt is used for sudo too, for a packet capture or a log.
- A saved sudo password goes only to the user it was saved for, not to a session opened with another user.
- Export and import carry the credential picked under **Become password**. Without **Link to existing credentials** an import does not point it at one of yours.

## [1.8.5] - Safer deletes, live production marks and values for saved commands

Safer where a slip hurts: the mark for production reaches tabs that are open, a delete says what and where, and a saved command asks for its values.

### Databases

- **Sensitive** set on a connection or its folder counts at once in Database and Kafka tabs that are already open. A tab from before the mark used to run a write without asking.
- A Kafka delete removes the topic or group that the question named, also when another one is picked meanwhile.
- A Redis password without a user name can be saved and used, under **New login** too. Where a user name is needed, the form says so.

### Files

- Deleting asks with the name, the kind and the server, and Cancel has the focus. A folder that is not empty says so instead of "Failure".
- Deleting a link removes the link. One that leads to a folder could not be deleted.
- When a file has changed on the server since you opened it, the refused save stays on the screen, with your text to copy and a button to read the file again. **Discard** used to show the old text, and the next save was refused the same way.

### Commands

- **Run command** has fields for the values of a loaded snippet, and asks before it runs with one left empty. `${svc}` used to go to the servers as it was, where it became nothing and the command still counted as done. Copied results show the command with its values.
- The shipped snippets **Tail a log** and **Service logs** have working defaults. **Load default snippets** corrects the ones you have.

### Tunnels

- A forward starts also when the last opened tab of its connection is a database or Kafka tab. It used to say "session not connected".
- **Open URL...** offers the port the tunnel listens on now, also after **Start on a free port**. With the saved port another program's page could open.

### App

- A bare IPv6 address works as a hostname.
- **+ Connection** on a folder takes `user@host:port`, as the other ways to add one do.
- Under Settings, a VPN profile shows that it is used without a reload, and Sync shows this machine's version right after a pull.

## [1.8.4] - Sync, transfers and sessions hold when two things happen at once

Sync between your machines no longer loses an edit made during a push or a pull. Two file transfers no longer mix in one file, closing a tab ends its reconnect for good, and a server that turns you away right after the login now shows what it said.

### Sync

- An edit made while a push is uploading goes out with the next push. It used to count as pushed.
- A change from another machine that applies by itself, or with a click on the notice, is applied only if nothing was edited here in the meantime. Otherwise the notice stays and the choice is yours.
- When two machines push at the same moment, the one whose push was replaced says so and keeps its changes, instead of both reporting success.
- A pull takes only a snapshot that is complete. When another machine is pushing, it waits for that push. When that push was cut short, it says which machine to push from again.
- After a push that lost its connection, or an app closed in the middle of one, the machine recognises its own push and continues. No force push is needed.
- Every edit is noticed, also when the clocks of your machines differ, and also a changed address in an inventory folder you refresh by hand. Saving without a change no longer causes a push.
- On Google Drive, two files left under one name by two machines are cleaned up with the next push.
- Quitting waits at most 30 seconds for the last upload, and up to a minute more when the push is just being completed. One that is cut off is completed after the next start.
- An SFTP server that stops answering ends the sync with an error after a minute instead of holding it for good.
- The time of the last sync shown on the start page and in Settings counts pulls too.
- The push on quit counts for the storage in use. With SFTP, Dropbox, OneDrive or Google Drive the next start used to report a newer version, the machine's own.

### Sessions

- When a server closes the session as soon as it is open ("This account is currently not available"), the tab shows what the server said and how it ended. It used to look connected and stay empty.
- Closing a tab while it reconnects ends the reconnect too. The new session no longer stays open with no tab to show it.
- Deleting a connection while it is still connecting ends the attempt with a message. It could end the app.
- You can type while the lines of an initial command with a pause are still being sent, nothing gets mixed up.
- A recording has everything up to the end, also what a shell writes just before it exits.
- Output that comes while a terminal is moved to a split or another window is drawn in the right order.
- A tunnel started from two places at the same moment listens once. The second listener used to stay open until the app was closed.

### Files

- Two transfers into the same file no longer mix: the second one is refused with a message until the first is done. This goes for uploads, downloads, folders, copies between servers and transfers to many hosts.
- A file that gets shorter while it is transferred ends the transfer with an error. The incomplete copy no longer replaces the file at the destination.

### Connections and tunnels

- A click on the star while an edit is being saved no longer brings the old settings back.
- Converting an inventory folder to static connections brings each host's tunnels, bookmarks, sessions and launchers along. They used to be left behind where nothing showed them.
- Removing a bookmark while another one is being edited no longer overwrites a third.
- Two folders can no longer end up inside each other when both are moved at the same moment.
- In a Proxmox folder set to IPv4 addresses, a host that gets no answer during a refresh is asked about again, and otherwise keeps its known address. It used to fall back to its name and could not be reached until the next refresh.
- Switching quickly between connections no longer shows the login and jump hosts of the previous one.

### Credentials

- When a KeePass database, Bitwarden or Infisical cannot be read, a login that uses the last copy says so, one-time codes included. Until now nothing was shown.

### App

- Started again while it is still closing, the app waits and then opens. Before, nothing was left running.
- **Wails v3.2.0.** Large updates to a window that is busy for more than half a minute are no longer dropped, a failing call from the window no longer ends the app, links with a semicolon open in full, and on Windows the tray icon keeps its tooltip.

## [1.8.3] - Vault and backups stay whole, git keeps your own key

The vault, its backups and a pulled profile stay whole when something happens in between: a save during a sync pull, a full disk, a lock at the wrong moment, a second start of the app. In the local shell, git uses the ssh keys on your computer again for `git@` addresses, and one inventory host can be left out of that shell.

### Vault

- Changing a password or an API token keeps the previous one under Previous secrets first. When that cannot be stored, the change fails and the old secret stays. The ID and the secret of an API key are changed together or not at all.
- After a password was changed, every new login uses the new one.
- **Lock now** says so when the passphrase remembered on this machine could not be removed. Changing the master passphrase turns auto-unlock off, with a message, when the new one cannot be remembered.
- Only one ssh-tool runs on a profile at a time, also when it is started twice in quick succession. The second start hands over to the first.

### Sync

- A password or key saved while a pull is being applied stays, and goes out with the next push.
- The secrets of a pull are written in one step. When the vault is locked or the disk is full in the middle, the vault stays as it was and the pull counts as not done.

### Backup and restore

- A backup holds the connections and the secrets as of the same moment.
- The safety copy made before a restore is sealed with the passphrase the vault has now. Restoring a backup from before a passphrase change asks for both.
- Automatic backups are made only with the passphrase the vault has now.
- A restore that was cut off (a full disk, the app stopped at the wrong moment) is finished or dropped at the next start.

### KeePass and Bitwarden

- A local KeePass file is read again once it was saved, so what was changed or deleted there counts at the next login. When the file is out of reach, the copy already open serves on until the vault locks.
- An answer from the server that is no KeePass database, such as a sign-in page, leaves the offline copy in place.
- Locking the vault or syncing waits for a Bitwarden item list or login that is being read.

### Local shell

- An inventory host has **Use in the local shell** of its own (Inherit, On, Off), so one host can be kept out of the shell, or let in, without its whole folder. It stays with the host when the inventory is refreshed.
- `git fetch` and the like from `git@` a server's own address (`git@gitlab.example.com:...`) use your own `ssh` with the keys on your computer, also when the tree or an inventory has that server. It goes through the app when the server signs in as `git` there with a credential of its own, or when **Use in the local shell** is set to On on it or on a folder above it. A name only the tree knows still goes through the app, and for a connection that is not named by its address it is the way to. If you reach your git server only through a VPN or a jump host of the app, set that switch to On once.
- When a login through the app fails or is cancelled, the shell says that the keys in `~/.ssh` were not tried and how to use them.

### Export

- An export with credentials includes the ones picked for one-time codes, Kafka and databases.

---

## [1.8.2] - An LLM asks more, logins and tunnels stay with their server

Logins, tunnels and broadcast input stay with the server they were meant for, and an LLM you share sessions with asks in more cases than before, with a question that shows everything. If you share sessions with an LLM, or use read-only database connections, update.

### LLM access (MCP)

- **Read + run** runs a command without asking only when the app understands every word of it as the server's shell will. Anything else asks: parentheses, backslashes, comments, options that write or start a program. Quoted patterns such as `grep -E "a|b"` now run at once.
- The approval shows the whole of what happens: the complete Kafka record, the port of a bastion, where a remote forward listens, old and new bookmarks. Invisible and direction-changing characters are written out.
- A click counts for one question only, questions wait in line, and one that nobody waits for any more closes.
- What you take back while a question is open stays taken back. Marking a connection **Sensitive**, or disabling or deleting it, ends the share of its open session. Sharing a session of a marked connection by hand asks first and names the mark.
- Changing only the icon or its colour through the LLM no longer blocks the app.
- A command that fails says so in its result, endless output no longer fills the memory, and two downloads never share a local file.
- Quitting the app removes the bridge's address and token files. If your LLM client cannot connect after the update, restart it once.

### Databases

- Every database call of an LLM has a session of its own on the database its approval names. Temporary tables and settings last until the end of the call. A script that turns autocommit off is refused, and one that leaves a transaction open says that its changes were rolled back.
- Read-only connections refuse more: executable comments on MySQL and MariaDB, keywords glued to a number on SQL Server, and PostgreSQL functions that end sessions, touch the server or run SQL from a text.

### Session sharing

- **Stop** cuts every guest of a share off at once, **Kick** the one it is for. Each guest asks in a dialog of their own.
- With full control, a change of your layout no longer types stray characters into a session.

### Connections

- **Use a different credential** applies to the server alone. A jump host without a login of its own keeps the connection's saved one, or asks when there is none. With only another username picked, a password typed for it is not saved as the connection's own.
- **Network: Direct** stays direct when the connection goes through a saved bastion that has a network profile. If you relied on the bastion's VPN there, set Network to Inherit or pick the profile.
- A connection dropped on a pane that broadcasts joins the groups of that pane.
- A forward starts only in a session of its own connection, and the Forwards list shows nothing of the previous connection while the next one loads.
- A host of a dynamic folder linked or pinned while the folder was refreshing no longer shows up a second time next to its connection.

### Local shell

- A forward (`ssh -L`, `ssh -D`) belongs to the connection its name stood for when it was started.
- A connection renamed or moved while **Ask before opening** waits for an answer is not opened; run the command again.

### Credentials

- **Used by** lists Become passwords and the logins kept for hosts of a dynamic folder, so such a credential cannot be deleted by mistake. A host that is not in its folder now is marked **not listed now** and does not hold up a delete.
- Bitwarden: a custom field called like one of the item's own, such as Password or TOTP, is that custom field.
- KeePass: one-time codes come from the entry's fields, not from an attachment of the same name.
- KeePass and Infisical: a lookup that is under way while you edit the registration or lock the vault starts over or stops.

## [1.8.1] - Quieter sync, buttons that follow the theme

With auto-sync on, a server that came and went in a dynamic folder made the app upload the whole profile again and again. That is fixed, so update every machine that syncs. Buttons that ignored the theme, most visible in the light one, are fixed too.

### Fixes

- **Sync no longer uploads the profile because a server came or went** in a dynamic folder (a guest that stops and starts, a peer that goes offline). Every machine refreshes those lists itself: a pull no longer puts an older list over a newer one, and a folder that arrives with a pull starts refreshing right away instead of after a restart. A folder without auto-refresh still syncs its list when you refresh it.
- **Buttons that ignored the theme** now follow it: **Save for this host** on a host of a dynamic folder, and the same grey box in the KeePass, Bitwarden and Infisical pickers, session recordings, the packet capture, the SFTP file viewer, publishing to a catalog and a few smaller places. It showed most in the light theme.
- **High contrast theme**: words on coloured buttons are dark again; they were white on pale blue, green and red.
- **The selected entry in the KeePass, Bitwarden and Infisical pickers** is readable: a light tint instead of a solid lavender row.
- **The main button in the Kafka tab and in the catalog enroll dialog** keeps its colour under the pointer; it turned grey with dark words on it.
- **Use different credential...** on a host of a dynamic folder keeps its name while the fields are open; it turned into a bare X in the middle of the other buttons. The fields now have a title and a **Close** of their own, on connections too, and no longer mention Ansible on hosts that come from somewhere else.

## [1.8.0] - ssh and scp from the local shell, your ssh config as a folder, Check connection

Open a local shell in ssh-tool (PowerShell, WSL, bash, zsh) and type `ssh app1`: you are on the server from your tree, through its VPN and jump hosts, with the login saved in the app. `scp`, `sftp` and `git` work the same way; switch it on in Settings > Shells.

Your `~/.ssh/config` can now be a folder in the tree that follows the file, so there is nothing to import again when it changes. And when something does not connect, **Check connection** goes the whole way and says where it stops and why.

### ssh, scp and git in the local shell

- **Type `ssh app1` in a local shell of the app** and you are on that server. `ssh`, `scp file app1:/tmp/`, `sftp` and `git clone app1:/srv/repo.git` in a local shell of the app go through the app: with its VPN, jump hosts and saved login. Passwords and keys stay in the app, your `~/.ssh/config` stays as it is, and names that are not in the tree go the usual way. PowerShell, cmd, WSL, macOS and Linux.
- **The Tab key offers the names**: `ssh app<Tab>`, in bash, zsh, fish and PowerShell.
- **Hosts others have named** (an inventory, a shared catalog) are typed with their folder when the name has a dot or is an IP address and is not the host's own address: `db.example.com.vms`.
- **Off until you switch it on** in Settings > Shells. Only the app's own local shells can use it, not other terminals. Folders and connections marked **Sensitive** are left out until you switch them on with **Use in the local shell**, and **Ask before opening** asks here too.
- **A name that does not work says why**: "app1 is marked Sensitive in ssh-tool, so this shell does not use it", above the "Could not resolve hostname" of ssh. The hint that all this exists is a line at the top of a local shell now, and stays until you close it.

### Your ssh config in the tree

- **Your `~/.ssh/config` as a folder.** A dynamic folder with the new provider **SSH config file** shows the hosts of the config and follows its changes, `Include` files too. Address, user, port, keepalive and jump hosts come from the file. You can leave hosts out by pattern, remember a login per host and use sessions and forwards as on any inventory host.
- **Add a host to your ssh config from the app.** **Add host...** on such a folder asks for address, user, port, jump host and key file, and `ssh name` then works in a terminal too. These hosts live in a file of their own (`~/.ssh/config.d/ssh-tool`) and can be edited and removed in the app. If your config does not read that file yet, it gets one `Include` line, after you agree and with a copy of the old config; what you wrote yourself is never changed. A folder on another file than `~/.ssh/config` needs `ssh -F` in the terminal.
- **A host from your ssh config says the file and line it is written at**, and **Open at this line** opens it in your text editor.

### Connecting

- **Jump hosts ask for their login.** A bastion without a username, a credential or a working password used to end the connect with an error ("no username", "no credential assigned"). Now Connect asks, hop by hop, and says which one it is ("Jump host 1 of 2: edge-1"). A bastion can have a different login than the host behind it. **Save** keeps it on the bastion's own connection, for every host behind it. Batch runs and fleet checks still never ask.
- **Change the username at the password prompt.** The prompt shows who is signing in and you can type another user, for example when a shared connection names a colleague. Tick Save and the username is kept with the password.
- **Remember a typed username** on a saved connection, as inventory hosts already offered (off by default).
- **A jump host that cannot reach the server behind it** says so in words instead of a raw channel error.
- **Show steps** names a bastion's own stored password instead of "signs in with none".
- **A saved bastion signs in as its own user** when that user comes from its credential. Used as a jump host it took the username of the host behind it.
- **The password prompt says what was refused**: which key or saved password, for which user, and where the two are set ("Alder key (from Alder) was refused for user root (set on web3)").
- **Moving a connection to another folder says when its login changes** ("db2 now has another user: deploy (was ops)"), and a click undoes the move.
- **SSH keys with a passphrase work.** A pasted or generated key with a passphrase was saved but could never sign in. It is now stored without the passphrase, inside the encrypted vault, so a revealed copy has none either. For a key saved earlier, use **Rotate key** in Credentials and paste it again.
- Cancelling at the host key or login prompt says so instead of "SSH handshake failed", and an old connect error goes away once you save a login or a setting.

### Finding out what is wrong

- **The tree marks a login that is not the folder's**: a small sign where the user, credential or port differs, with both values when you point at it. Settings > Connection tree turns it off.
- **Check connection** goes the whole way with what is saved: the VPN, every jump host, the server and the login, one line each, and says where it stops and why. It opens no shell, asks for no login and closes again. In the right-click menu, next to **Show steps**, and as **Check login** beside every connection that uses a credential, for after a password change.
- **A connection moved into a folder says when it keeps its own** user, port, credential, jump host or network instead of the folder's. Click the message to use the folder's.
- **Find largest directories** works in a container: its disk is listed, and files like `/etc/hosts` are not taken for one.
- **Check connection is next to the error**, in the message of a failed connect and beside **Reconnect** on a lost terminal. For a connection that opens as a screen (VNC) it checks the screen's port.
- **A way that died is found out in seconds.** When a VPN or a jump host dies while you work, the next connect says which one instead of waiting on the old session, and gets through by itself when the way is back. A database or Kafka tab says that the SSH connection under it was lost, after about twenty seconds instead of a minute and a half or a bare "unexpected EOF".
- **A lost terminal says so**: "the connection was lost" instead of a protocol error.
- **Disk usage, system status** is in the terminal's Tools menu too.
- **Check all logins** on a credential signs in on every connection that uses it, through folders too, and lists where it fails.
- **Check all logins says why** a login fails, keeps its list until the next check or a new secret, and a click on a row checks that one step by step.
- **Check all logins on a folder** or on several selected servers, from their menu.
- **Check connection for inventory hosts**, in their menu and on their page: Proxmox, cloud, Ansible and `~/.ssh/config` hosts.
- **A dead jump host behind a VPN that works** no longer sends you to the VPN: "No answer at jump host prod-bastion", "The VPN works, but this host is not reachable behind it".
- **Check connection says when a jump host borrows a login**: with none of its own it takes the credential of the server behind it, and now that is written on its line.
- **Processes on Alpine and other BusyBox systems** are listed.

### Several connections at once

- **Save a command together with its servers.** In **Run command**, **Save...** keeps the command for the servers you ran it on, or for everything in the folder, also what is added later. It is on Home and in Ctrl+K from then on, and one click runs it.
- **New host keys in Check all logins come together.** The check no longer stops to ask at every server: it goes through all of them, then lists the new keys with their fingerprints, and one click trusts them and signs in there. The question about several unknown hosts lists every fingerprint too, not just the first.
- **Facts of servers you picked by hand** are on Home too, the last run of them.
- **Choose the tabs of a workspace.** **Save current as...** lists the open tabs and saves the ones you leave ticked.
- **Batch edit shows what it does before it does it**: a list of connection, value now and value after. "Inherit" alone did not say what it takes away, nor what the folder puts there.
- **Add to workspace** says that the workspace is not saved yet, and a click saves it.
- **Run command works on one server and on a folder** too, from the right-click menu; before, only on two or more selected servers. A refused login says what was tried and for which user: "ops-key (from production) was refused for user root (set on app1)".
- **The quick palette (Ctrl+K) finds the tools for several servers**: Run command, Compare file, Gather facts, certificates, transfers and Copy SSH key, for what is selected in the tree.
- **Close all tabs** and **Close other tabs** in a tab's menu. When sessions are open they ask first; hidden tabs stay.
- **A tab dragged into another one comes with everything in it.** A Database, Kafka or SFTP tab dropped on a pane became an empty terminal, and of a split tab only one pane came along. Now all its panes move, each still a terminal, database, Kafka tab or file browser (which starts in the home folder again). Dropped on a tab you share with guests, or merged with it into a grid, it asks first and names what they will see.

### Production

- **Ask before opening.** A new switch on a folder or connection (General, next to Sensitive): a terminal, tunnel, console, database or Kafka tab there opens only after you confirm. A selection or a workspace asks once and lists the connections it is about. One connection can opt out of its folder's setting. It is your own choice and is never sent to a catalog.
- **Run command asks too** where "Ask before opening" is on, once for all its servers.

### Import

- **`~/.ssh/config` imports the way ssh reads it.** Settings from `Host *` and `Host web-*` now reach the hosts they match; before, they were dropped without a word. `LocalForward`, `RemoteForward` and `DynamicForward` become port forwards, `ServerAliveInterval` the keepalive, and `ProxyCommand ssh -W` a jump host. Two names on one `Host` line with the same `HostName` are one connection, the second name its tag. A jump host that only a pattern describes (`Host jump*`) gets its address, user and port from it. `Match` blocks on a host name or user are followed too, and a comment at the end of a line is not taken for a part of the value.
- **Imported jump hosts are linked** to the bastion's own connection. A VPN or a password you set on the bastion counts for every host behind it. That goes for a bastion you already had, when a second config names it the same.
- **PuTTY sessions keep their SSH proxy and tunnels**, as a jump host and port forwards.
- **What was not taken over is listed** after a `~/.ssh/config` or PuTTY import, by setting and connection. The import itself reads no keys; their paths are in the Notes. A jump host that matches none of your connections is listed with the connections that use it, a `ProxyCommand` with its whole line.
- **An import leaves to the folder what the folder already gives.** A `~/.ssh/config` or PuTTY import into a folder with a username, port or jump host no longer writes the same value on every connection, where a later change on the folder would not reach it. The summary lists what was left to the folder and what is written on the connections.
- **The jump host of an import can move to the folder.** When several imported connections go through the same jump host, the summary offers to put it on the folder; what goes without one stays that way.
- **Add the keys after a `~/.ssh/config` import.** The summary lists each key file with the servers that use it; **Add key** puts it into the vault as one credential and sets it on those servers that have no login yet. It asks for the passphrase when the key has one.
- **Files on another computer are not taken over from an archive.** The path of a key or an inventory file on a network share (`\\host\share`) is cleared with a warning, in the preview too: set it yourself if you want it. **Add key** after a `~/.ssh/config` import does not read from there either. WSL paths and drive letters work.

### Log tail

- **Sudo only when it is needed.** A log your user can read opens without sudo. When it is needed and no saved password fits, the window reliably asks; before, it could sit at "Waiting for log output..." forever. A wrong password is asked for again, and a log that cannot be read says why instead of retrying without end.
- **All the lines you ask for.** Up to 5000 are kept and searched, the newest 2000 matches are shown; before, about 400 arrived and the filter searched only those without a word. The counter now says when older lines have dropped out.
- **Packet capture** asks for the sudo password right away too.

### VPN and tunnels

- **A WireGuard VPN is "up" once its server answers.** Until then it is yellow and says "no reply yet". A connect that fails because of it names the VPN ("VPN office did not answer") and says the jump host was not contacted, instead of blaming the jump host. That holds for a VPN that worked a moment ago and died, too.
- **Stop ends a port forward for real.** Connections already open through it are closed too; before, a browser could go on loading pages through a stopped forward.
- **A list of active port forwards** opens from their count in the status bar: address, the whole way through VPN and jump hosts, Open URL and Stop.
- **A VPN can ask before it connects, or wait for you.** New on each network profile: **When something needs it** connects it as before, asks first, or leaves it down until you press Connect. Several connections opened together ask once. The question names what you open. When a command in a local shell caused it, Enter does not answer it: click the button, so a key meant for the shell connects nothing.
- **A VPN login that was refused or cancelled is not tried a second time** on a profile in Auto mode.
- **Disconnect and Pause on a VPN say what they cut**: the terminals, tunnels, databases and screens that go through it, before they do.
- **Disconnect on a VPN means it.** An open database or Kafka tab, or a terminal that reconnects, brought the VPN back within seconds. Now it stays down until you connect it or open something that uses it, and the tab says so.
- **The browser of a VPN profile closes its port with it.** The local SOCKS port stayed open for half an hour after the window was closed or the VPN disconnected. It closes with the window. Disconnect and Pause stop what goes through it, and the port itself stays taken until you close the browser, so nothing else on this computer gets its pages: open the browser again to go on. It is listed under Tunnels while it works.
- **Tunnels shows the way of a running tunnel** too, through VPN and jump hosts.
- **Bulk edit can set the network profile**, or remove it, for all selected connections. A click on the VPN in the status bar opens that VPN's page.
- **Web pages through this tunnel** is now the heading above a forward's bookmarks, and a page opened with Open URL can be saved with one click.
- **A VPN that stops answering later** turns yellow too and says "not answering", with the time it was last heard.
- **Connect & start starts that one forward**, without a terminal and without the connection's other forwards. It ends with **Stop**.
- **A bookmark opens web addresses only**, `http` and `https`.

### Databases and Kafka

- **A VPN stays up under an open Database or Kafka tab.** With no terminal open through it, it was stopped as idle after two and a half minutes and the tab lost its server.
- **Add database...** in a connection's right-click menu opens its Services tab with the database switched on.
- **Kafka has its row in the tree**, under its connection next to the databases, and opens on a double-click. The badge that folds the databases away covers it too. To leave it out, set **In the tree** to Hidden in the Kafka settings of the connection or its folder.
- **A database or Kafka tab waits for your answer.** The time limit no longer runs while a host key or login question is on the screen; before, the tab gave up with "context deadline exceeded" after about 20 seconds.
- **A Kafka tab turns red when its brokers stop answering**, as a database tab does, and green again when they are back. After a VPN disconnect it stayed green until you reloaded it.
- **Estimated row counts are marked** with "~" in the table list, a Redis sample with "+". **Count rows** in the menu gives the exact number.

### Files (SFTP)

- **Large files on a fast network no longer freeze the window.** While one was copied, the app redrew its progress over a thousand times a second, and Cancel came too late.
- **A file browser that moves keeps its place.** Splitting a pane or dropping its tab into another one started it in the home folder again, dropped unsaved text and lost the row of a running transfer, with its Cancel.
- **View reads the file again**, also when it is the one already shown. Before, the preview kept the old text after the file had changed on the server. Unsaved edits ask first.
- **Copy to another server.** Select files and folders in the file browser and use **Copy to server...**, or drag them into another server's file browser. The data goes through your computer without being stored there, so the servers need no connection to each other. Files keep their permissions, and you are asked before anything is replaced. Before, such a drag did nothing and did not say so.
- **A cancelled transfer** says what stays on the server and that doing it again continues.
- **Follow shell** is written on its button, which had only arrows that looked like a transfer.
- **An upload that broke off** no longer risks a gap in the file when it is resumed.
- **Copy to server** picks no server for you, and says how to get one into the list. A finished copy stays visible longer.
- **An upload starts a new partial file** when something else than a partial file has its name on the server.
- **Names that a Windows server would read as a path** are refused when files are copied from one server to another.

### Editor and display

- **New folder** shows where it will be created and lets you choose another place.
- **New folder** has **Top level** one click away when a folder is selected.
- **Delete in the tree** no longer offers to delete the connection when the arrow keys have moved to a database or bookmark row under it.
- **One Save for a connection.** A typed password (SSH or VNC) is stored by **Save** together with the other changes; the separate **Set** button is gone. Leaving the connection with an unsaved password asks first, as for any other field.
- **Show steps lists the whole way to a bastion** that has a jump chain of its own, not only a note about it.
- **Hints and tab labels are easier to read**, in the dark and the light theme.
- **The light theme's coloured text is stronger**: links, connected hosts, warnings and errors, the primary button and the active tab are darker and fully saturated, so they read well and still stand out from plain text. Icons, dots and backgrounds keep their colours, and the dark theme is unchanged.
- **Yellow in the light theme is yellow**: reconnecting, warnings and favourites looked brown or orange. Buttons and labels on a yellow background have dark text. The explanation under a connect error, pale pink before, is readable.
- A connection outside any folder says "(not set)" instead of "(inherit from folder)", and the jump host list no longer writes "(root)", which read like the user root.
- Escape closes the publish dialog, or only the folder list when that is open. It also closes Quick connect after a failed connect, the **+** menu, the menu next to **Local shell** and the tab menus.
- The tab, workspace and **+** menus close as soon as you press anywhere else or switch to another window.

### Secrets and consoles

- **Rotate password says what it changes**: only the password saved in ssh-tool, not the one on the servers.
- **A new vault passphrase arrives with sync.** When the vault passphrase was changed on another machine, a pull asks for the new one and applies the passwords and keys right away, instead of asking for a restart. It is this machine's vault passphrase from then on.
- **A pull leaves this machine's own logins alone.** The SFTP password or key typed into the sync settings and the Dropbox, OneDrive or Google Drive sign-in were replaced by, or deleted for, those of the machine that pushed. With different vault passphrases the sync passphrase, catalog sign-ins and the KeePass and Bitwarden master passwords went the same way.
- **Removing a saved secret says when it failed.** Forgetting a password, deleting a credential or disconnecting cloud sync used to report success even when the vault file could not be written, or was locked, and the secret came back at the next unlock. Now it is kept and you are told. A sync pull that cannot remove a secret fails the same way and tries again on the next pull.
- **Replacing a key** starts with pasting the one you were given, not with generating a new one, and the old key is kept under **Previous secrets** like a password. Afterwards the page says which open sessions still run on the old key and closes them if you like, and names the key file `ssh` in a terminal still uses.
- **Pausing a network profile while it connects** keeps the tunnel down; before, a tunnel that was still starting came up anyway.
- **A Proxmox guest you disable** can no longer be opened again with Reconnect in its open console.
- **A refused VNC console says why**, in the server's own words.
- A search in the terminal no longer replaces what you copied.
- **The saved password answers sudo only on the server it belongs to.** After you point a connection at another server, a log tail, packet capture or service action in a session that is still on the old one asks for the password.
- **A pull is done only with its passwords.** With auto-unlock off, and another vault passphrase on the machine that pushed, cancelling that question leaves the pull open: the app keeps nothing on the disk for later, says that the remote is newer, and you pull again. On a computer with auto-unlock on they come with the next start, and Settings > Sync says so for as long as they wait, with a note that they replace what you save until then.
- **The host key question ignores a click in its first moment**, which may have been meant for the question before it.
- **Push waits for the passwords of the last pull.** While they are to come with the next start, a push is refused and says so.

### Shared catalogs

- **A folder takes a catalog placeholder** in its credential list, also one nobody has bound yet, so one placeholder can serve everything below it. **New credential...** is in a folder's list too, as it is on a connection.
- **Your own username is pointed out before you publish.** The publish dialog lists every username that would go, and the one that looks like yours is left out unless you tick it.
- **Adding a catalog without a vault** opens the vault dialog instead of failing with "unlock the vault first"; Home says when there is no vault yet.
- **New connection in the catalog** takes `user@host:port` and opens on the catalog record, so what you fill in next reaches everyone rather than only you.
- **A new placeholder can be picked right away** in a catalog record's Credential list; before, you had to bind it yourself first.
- **New credential...** sits at the end of the connection's Credential list.
- **Publish to catalog** is in a folder's menu before you have a catalog and leads to adding one. Where you may not publish, the dialog says whom to ask. **Manage access** opens that folder's or connection's page.
- Placeholders are explained where they appear, and a catalog without any no longer claims it "asks for nothing".
- The "syncing" badge no longer stays on after a publish.
- **Settings from a catalog count only under their exact names.**

### Dynamic inventory

- **Converting a folder to static keeps the way through it.** A pinned host, a connection or another folder that used one of its hosts as a jump host now points at the connection made from it; before, it failed with "the inventory folder of the jump host was deleted" or "not in the inventory".
- **An Ansible inventory's changed user, port or jump host** arrives with the timed refresh. Before, it took a refresh by hand unless something else about the host changed too.
- **Proxmox nodes on the preferred subnet.** With **Hostname source** > **IPv4 address** and a preferred subnet, a Proxmox node whose own address is outside the subnet (a public address, say) now connects to its address inside it, read from the node's network configuration (an internal bridge, for example). Before, it fell back to its name.

### Linux

- **Starts without a D-Bus session bus**, for example in a container or a minimal desktop. The app ended right away there; now only the desktop notifications are off.

## [1.7.1] - Vaultwarden 1.38 works again

A fix for everyone who reads credentials from Vaultwarden or Bitwarden: Vaultwarden 1.38 and later refused the app's sign-in, and accounts created there use a newer encryption the app could not read. If you use Vaultwarden, install this before or right after you update the server.

### Vaultwarden / Bitwarden

- **Signing in to Vaultwarden 1.38 and later.** The server refuses a client that does not say which version it is, and the app did not. Connections went on with the copy from the last sync, so new items and changed passwords did not arrive; without such a copy, credentials from the server did not work at all.
- **SSH-key items stored in Vaultwarden are offered**. Vaultwarden left them out of the sync for the same reason.
- **A sync the server refuses says why.** **Sync** used to say that the server was unreachable and that the cached copy was in use.
- **The offline copy stays until a newer one can be read.** An answer the app could not read used to replace it, and with the server away nothing was left to sign in with.
- **Accounts with Bitwarden's newer encryption (V2) can be read**, organizations included. Vaultwarden 1.38 gives it to every account created there, and an older account gets it when it is upgraded.

## [1.7.0] - Inventory hosts work like connections, link to an existing connection, steps under the Path

Hosts in a dynamic inventory folder now take persistent sessions, launchers, port forwards and bookmarks like saved connections, and one can be linked to a connection you already have so it shows once. Sessions and launchers can wear their own icon or image, **Show steps** explains every hop of a chain, and a saved bastion signs in with its own stored password.

### Dynamic inventory

- **Proxmox guests by IP address.** A Proxmox dynamic folder can now connect to the address a guest reports instead of its name, for guests without a DNS record: **Hostname source** > **IPv4 address**, read from the QEMU guest agent for VMs and from the interface list for containers. An optional preferred subnet picks the right address when a guest has several. Proxmox nodes take their address from the cluster status. A guest that does not answer keeps its name, as before.
- **Sessions and launchers on inventory hosts.** A host in a dynamic folder (Proxmox, Hetzner, Ansible and the rest) now takes persistent sessions and launchers like a saved connection: **New session...** in its right-click menu, the same editor and status dot, and they connect the way the host does. They are kept per host across refreshes and sync with the profile; **Pin as connection** brings them along.
- **Link an inventory host to a connection you already have.** **Link to connection...** in an inventory host's right-click menu says that an existing connection - a catalog copy of a VPN gateway, say - is that machine. The host then shows once (it leaves its inventory folder and Ctrl+K), jump chains through it use the connection, and a folder whose connections go through the gateway, with the gateway inside it, now dials the gateway directly instead of through itself. **Unlink** on the connection's **Connection** tab undoes it. A jump chain through a pinned host now goes through its pinned connection too; before, it said the host was no longer in the inventory.
- **Forwards and bookmarks on inventory hosts.** A dynamic-folder host now has its own port forwards and SOCKS bookmarks, in a **Port forwards** section of its pane: **Start**, **Connect & start**, auto-start on connect and restore after a reconnect work as on a saved connection, bookmarks marked **In tree** show under the host, and Ctrl+K finds them. They are kept per host across refreshes, sync with the profile, and **Pin as connection** copies them. Tunnel mode stays for saved connections.
- **Icons for sessions and launchers.** A row under a connection or an inventory host can have its own icon and colour, or an uploaded image as connections can (**Icon** in its editor). It shows in front of the name, and a small mark after the name still tells a persistent session from a launcher.
- **Remembered credential and username can be edited without connecting.** **Use different credential...** now opens with the remembered credential and username already in the fields, and **Save for this host** stores what you set there at once; before, they were only saved after a connect that worked. The remembered line above the panel stands out more.

### Connections

- **Steps under the Path.** **Show steps** under a connection's Path lists every step (network, each jump hop, the host) with the `user@host:port` it dials, what it signs in with and where each value comes from, so a chain that does not connect can be checked without opening each hop. A saved-connection hop shows the bastion's own effective values; an unbound catalog placeholder shows in orange. Folded by default.

### Catalogs

- **Follow the catalog's Vaultwarden item when you are ready.** When a catalog moves a placeholder you bound yourself to a shared Bitwarden / Vaultwarden item, your own credential keeps working; the placeholder now says the catalog has an item for it, and **Use the catalog's item** switches you over once your Bitwarden / Vaultwarden server can read it (in Settings -> Catalogs and under the Credential field). Unbinding such a placeholder finds the item at once, also with several servers registered.
- **Dismiss a catalog that cannot sync.** The issue in the status bar and on Home has a **Dismiss** button, for a catalog that is out of reach on purpose (off the VPN, at home). It stays hidden until that catalog has synced again; its folder in the tree still says the sync failed.

### LLM (MCP)

- **The activity log keeps the explanation.** What the LLM said a command does and what ssh-tool saw in it, as the approval prompt showed them, now stay with the entry in the **LLM activity** panel (click it to open) and in the audit log, for approved and denied commands alike. Later you can compare the LLM's claim with what actually ran. When a database statement carries a password, which the log hides, its explanation is not kept either.

### Audit log

- **Automatic retention.** Settings > Audit log > **Keep events** deletes events older than the time you pick (30 days up to 5 years), at start and once a day. The default stays **Forever**. It applies to this machine only: neither profile sync nor a backup restore carries it.

### Home

- **Hide a folder in the Fleet list.** **Hide** on a row takes a folder whose facts run no longer matters off the list; it comes back with the next facts run there, or through **Show hidden folders** at the bottom.

### Fixes

- **A saved bastion signs in with its own password.** A jump hop that names a saved connection now tries the password stored on that connection, as a direct connect to it does; it used to offer only the connection's credential, so a bastion with just a saved password failed as a hop. A chain that stops at its bastions (the shared bastion, the VNC console, the certificate check) no longer offers the last bastion the target's password either.
- **A published bastion no longer jumps through itself.** Publishing a folder whose jump host sits outside it (a saved bastion or an inventory host, such as a VPN gateway for that customer) sends a copy of the bastion into the published folder. The copy took the folder's jump chain and network profile, so it pointed at itself; on the publisher's machine, where the folder keeps the original jump host, it really dialled through itself. The copy now says it connects directly when the original does. For a copy already published, set its **Jump host** to **None** and, when the original uses no network profile, its **Network** to **Direct - no tunnel** (in the app or in the catalog web).
- **Each machine keeps its own tree.** Which folders are open in the connection and credential trees, and which bookmarks, databases and sessions are folded under a connection, no longer travel with profile sync: a pull used to reopen this machine's tree the way the other machine had it. The first change after updating moves the state out of the synced profile.
- **Every connect shows its progress.** Opening a tree bookmark, **Connect & start** on a forward, dropping a connection into a split and reopening a closed tab now turn the Connect button and the tree row into "Connecting..." with the stage (VPN, TCP dial, handshake), as a double-click does; before, nothing showed until the tab appeared. A starting tunnel shows its stage in the header too.
- **A pull that restarts the app keeps this machine's own settings.** When a sync pull needed a restart to apply, the restart brought along the other machine's per-machine settings (window layout, CI runner, app proxy address), which a pull without a restart already kept. Both now keep them.
- **A pull that needs a restart for its passwords keeps what you change meanwhile.** When a sync pull applied the profile live but needed a restart for secrets under another passphrase, the restart replaced the whole profile with the pulled copy again, undoing anything changed in between (an edit, a link). The restart now swaps only the secrets.
- **Inventory refreshes and sync pulls stay out of each other's way.** A dynamic folder refresh that was still fetching when a sync pull (or an edit) changed the folder's provider settings no longer writes the old provider's list, nor drops the sessions, forwards and links of hosts only the new one lists; a Proxmox console opens against the cluster its guest was looked up on. A pull that brings a pin for a host this machine has linked keeps the pin and drops the link.
- **Take over answers the click at once.** Taking a VPN profile over from another machine first writes a request to the sync server, which can take several seconds; the dialog showed nothing until then. It now says it is sending the request, and cancelling during that time no longer leaves the take-over waiting in the background.

- **Esc cancels a multi-line paste.** The paste confirmation took Enter but ignored Esc; Esc now cancels it.
- **A dynamic folder's refresh error shows once.** With an unreachable provider, every change in the tree (deleting a few connections, say) showed its refresh error again, which looked like a refresh each time; it now shows once until the error changes.
- **Proxmox console through the folder's VPN.** The console of a Proxmox VM, container or node now goes through the WireGuard (or other) network profile the folder's inventory uses, like its refresh and SSH do. Before, it went out directly and timed out when the Proxmox is only reachable over that VPN.
- **Usernames in the publish review.** Publishing to a catalog now lists which username goes where in **Review free text**: on the folder that sets it (marked folder level, as everything below uses it) or on the connection with its own.
- **One closing line for an inventory host's tab.** When a session on a dynamic inventory host ended, its terminal printed `[session closed: undefined]` before the line with the real reason. Only the real one is left.
- **Cancelling a connect or reconnect stops it.** A server that accepted the login and then never opened the shell could keep a cancelled connect (and the automatic reconnect's timeout) waiting; it now ends at once. A username prompt left open by a cancelled or timed-out connect closes by itself instead of waiting for an answer.

### Under the hood

- **Wails v3.1.0.** The desktop shell moves to the latest stable Wails: on Windows a request body is kept when WebView2 leaves out its length, each Go event listener gets its events one at a time in the order they were sent, the tray keeps its icon when Explorer restarts, a dismissed notification no longer counts as a click, and Linux reads dark mode from the desktop settings portal.

## [1.6.0] - Persistent sessions, launchers, Become user

Persistent sessions that keep running on the server between connects, launchers with their own user, directory and command, Become user to work as another user right after login, and LLM approval prompts that explain the command in plain language. A login prompt now says why a stored password could not be used, and a pull no longer takes away your password manager registrations.

### Persistent sessions

- **Named sessions under a connection.** Right-click a connection > **New session...**, tick **Keep running on the server (tmux)** and give it a name (`build`, `logs`, `claude`). It is a row in the tree that opens a shell which keeps running on the server when the connection drops, the laptop sleeps or the app closes; open it again and you are back where you left it. It runs in tmux on the server, on a socket of its own so your own tmux is untouched, set up to behave like a plain terminal (no status line, wheel and scrollback as usual).
- **Where it stands at a glance.** The row shows whether the session is open here, open on another machine (opening it here takes it over), running with nobody attached, or not running. Sessions found on the server without a row can be added to the tree.
- **End session** stops it on the server; closing the tab only detaches. **Rename** renames it on the server too.
- **Synced, not published.** Rows travel with profile sync so every machine reaches the same sessions; they are never published to a catalog.
- Reconnect, workspaces and restarts go back into the same session, and the initial command runs only when a session starts, never into one you attach to.

- **Launchers: more rows under a connection.** A row does not have to be a tmux session: left unticked it opens an ordinary shell with its own user, start directory and command, a new tab every time (`nginx logs` in `/var/log/nginx`, or two rows that log a tool in as two different users). Click a row and its own editor opens on the right, like a connection's; blank fields use the connection's settings.

### Become user

- **Switch user after login.** A connection or folder can set a **Become user** (Terminal tab): the app runs `sudo -iu` or `su -` instead of your shell and types the password from the vault (your connection's password for sudo, or a chosen credential). A refused password is not retried. The initial command runs as the new user. Works with or without persistent sessions, and goes to a catalog as its own publish category with the password as a placeholder.

### Editor and tree

- **The connection editor reads top to bottom**: name and host, then user, credential and password, then the options. **Disabled** and **Sensitive** are one-click **Inherit / On / Off** buttons that show what you inherit and from where, and on the **Terminal** tab **Switch user** is its own group above the initial command.
- **Put a shared catalog where you want it.** Its root folder can be dragged anywhere at the top level or into one of your folders instead of always sitting first; deleting that folder brings it back to the top.


### LLM (MCP)

- **Approval prompts explain the command.** When an LLM asks you to approve a command, text to type, database statements or a Kafka record, the prompt now shows the LLM's own plain-language explanation of what the whole thing does, what it changes and how to undo it (marked as unverified; a call without one is refused), and a list of what ssh-tool itself spots in the command: sudo, deletes, overwrites, piping into a shell, service restarts, package changes, DROP / TRUNCATE, DELETE or UPDATE without WHERE, Redis FLUSHALL and more.

### External secrets

- **A password prompt says why it appears.** When a VPN login (OpenConnect, OpenVPN, Check Point) asks for a password, one-time code or second password that a credential should have filled in, the prompt now names the credential and the reason: its KeePass / Bitwarden / Infisical store is not registered on this machine, out of reach, or the item is gone. Before, the reason was only in the log.
- **Credentials whose store is not registered here are marked.** Store registrations stay on each machine while credentials sync, so a credential can point at a store this machine does not have. It shows **unavailable here** in the credential list and a note in its editor, and the status bar issues list one entry per store kind with **Open Settings** on the right External secrets tab.

### Terminal

- **Ctrl+K finds sessions and launchers.** The quick palette lists the rows under your connections by their own name and the connection's (`lab / build`); Enter opens one the way the tree does, back in its tab when it is already open.
- **Copy and Tools menus in split panes are no longer cut off.** In a split, a pane's header menus were clipped at the pane's edge (hidden under the neighbouring terminal); they now open over the other panes and stay inside the window.

### Fixes

- **The update dialog checks again before it opens.** Clicking the "available" pill showed the version found by the last periodic check (up to six hours old), so with a newer release out it named the older one; it now asks first and names and downloads the newest.
- **Sync on Windows: no restart when a scanner holds the vault for a moment.** Replacing `vault.enc` (and the auto-unlock file) is tried again for a few seconds when Windows refuses it with "Access is denied", as happens while an antivirus or the search indexer has just opened the file; a sync pull used to fall back to "restart needed" for that.
- **A pull no longer takes away your Vaultwarden / Bitwarden servers and KeePass databases.** Their registrations and master passwords belong to each machine, as the guide says, but a pull that had to finish with a restart replaced them with the other machine's (none, if it had none), and a pull from a machine without them could delete their master passwords. A pull now leaves the registrations and their master passwords on this machine alone. A pull whose secrets cannot be written right now (Windows holding the vault file) stops with a message, its profile changes already applied, and you pull again; it no longer falls back to a restart that replaced the whole profile. A pull that still needs a restart (the other machine's vault has another passphrase, or this one has no auto-unlock) keeps the registrations, but their master passwords must then be entered again.
- **Auto-sync no longer pushes on its own every hour.** The vault's part of the change check was the file's time, which moved each time a catalog sign-in renewed itself; it now looks at the synced secrets only, so a push means a real change. The log names the kinds of secrets that changed.
- **Duplicate and split of a launcher open the launcher again**, with its user, directory and command; next to a persistent session they still open a plain shell.
- **Auto-sync says why it pushes.** Each automatic push logs which parts of the profile changed since the last one (names, and row counts for tables; never content), so a profile that keeps pushing without an edit can be traced.
- **Auto-reconnect no longer reopens a shell you left.** With auto-reconnect on, `exit` or Ctrl+D used to open a new shell a second later. Now only a lost connection or a killed shell (a reboot) is retried.

## [1.5.1] - Disabled connections look disabled everywhere

Disabled connections are now greyed out wherever they are listed, and connections at the top level of the tree can be disabled from their menu.

### Fixes
- **Connections at the top level of the tree can be disabled from the right-click menu**: connections that are not in any folder had no **Disable** / **Enable** in their menu (only the Disabled field in the editor) and did not look disabled in the tree. Both now work like everywhere else.
- **Everything that leads to a disabled connection looks disabled**: its database and bookmark rows in the tree, Quick access, Recent on the Home screen (its Connect button reads Disabled) and the search palette (Ctrl+K), where a disabled connection, inventory host, bookmark or stopped forward shows "disabled". The tooltip says where to enable it. A forward that is already running stays normal so you can still stop it.
- **Opening a disabled host from the search palette shows one message**: it used to show why it was refused and then a second "Connect failed" error. Now only the reason shows, or one line naming them when several marked hosts are disabled.

## [1.5.0] - Disable connections, save prompted passwords

Park a connection, folder or inventory host without deleting it, and keep the password you typed at a login prompt. Reconnect to a host that is still down no longer breaks the tab.

### Connections
- **Save the password you typed at the login prompt**: when a host asks for a password and has none stored, the prompt offers **Save password for <name>**. It is kept in the vault only after the login works, as the connection's own password (no credential is created) or, for an inventory host, with what is remembered for it (**Forget** on its detail pane). Never offered for a verification code.
- **Disable a connection, folder or inventory host instead of deleting it**: **Disable** in the right-click menu (or the **Disabled** field next to Sensitive in the editors) parks a host you do not use now but want to keep. It is greyed out in the tree and cannot be opened by hand, as a tunnel, from a workspace or in a fleet run, the reachability probe leaves it alone, and the LLM (MCP) does not see it at all, so only you can enable it again. A session already open stays open, a disabled bastion still works as a jump host for others, and on a folder it covers everything inside (**No** on a connection opts it out). An inventory host keeps it across refreshes; a catalog publish never sends it. Thanks to @Baksuzlija for the feature (#65).

### Settings
- **About shows how much of the profile comes from catalogs**: Profile statistics counts the connections and folders a shared catalog brings next to the totals, and About has a **Sponsor** button (GitHub Sponsors); the links below it are marked as opening in your browser.

### Fixes
- **The tab closes after `logout` even when the last command failed**: Ctrl+D or `logout` hands back the last command's exit status, so a failed command right before it kept the tab open as if the session had broken. A shell that ran for 10 seconds or more now closes its tab on any exit status; a quicker failure (a forced command, a broken profile) still stays open with its reason.
- **Reconnect to a host that is still down keeps the tab usable**: a failed Reconnect used to drop the session from its pane, so the Reconnect buttons and Duplicate did nothing afterwards and the pane showed no reason. The pane now keeps its Reconnect button and shows why the attempt failed, so the next click works once the host is back. Duplicate on such a tab opens a new session too (inventory and quick-connect hosts included) and reports a failure instead of doing nothing.

## [1.4.1] - Web bookmarks reach their site through the VPN

A web bookmark set to a network profile now sends its site into the VPN even when its name resolves to a public address on this machine.

### Fixes
- **A web bookmark behind a network profile opens its site through the VPN**: the profile's browser sends the name of a connection using the profile into the tunnel, but a bookmark's address was compared as a whole URL, so a site whose name resolved to a public address here went out directly.

## [1.4.0] - Catalog roles and suggestions, NetBird peers and SSH, progress on terminal tabs

Shared catalogs grow up: catalog-wide roles, access to a single connection, suggestions on records you can only read, and a guided start after you connect one. NetBird peers become a dynamic folder with NetBird SSH, and a program that reports progress (Claude Code included) shows it on its terminal tab.

### Shared catalogs
- **"Outline only"**: a catalog folder you see only because something inside it is shared with you now says so in the tree and its detail pane, in the same words as the catalog's web pages.
- **Your team's vault server, suggested by the catalog** (catalog servers from protocol revision 30): when a catalog names its Bitwarden / Vaultwarden server, an unbound placeholder for an item there and Settings -> External secrets offer **Add this server** with the address filled in. You still sign in with your own account; the app never contacts the server on its own.
- **Rename this device at a catalog** (catalog servers from protocol revision 31): Settings -> Catalogs -> Edit has the name the catalog's web pages list this machine under, with Rename. It still starts as the hostname.
- A catalog server upgraded while the app is signed in is picked up with the next sync: the app read the server's protocol revision only at sign-in, so newer features stayed hidden until you signed in again.
- **Catalog-wide roles** (catalog servers from protocol revision 28): a catalog manager can publish a new space and a catalog writer can make catalog-level placeholders from the app, not only admins, as the server allows.
- **Who to ask for access** (catalog servers from protocol revision 27): the line a catalog admin sets is shown where you lack access, on an outline-only folder and in Settings -> Catalogs while nothing is shared with you yet; its https links open in the browser.
- **The page after a catalog sign-in matches the catalog's own login page**: same colours and card, headed by the catalog's name, with a check or a cross for the outcome. After a successful sign-in it tries to close itself; most browsers keep a tab they did not open from a script, so it still says to close it.
- **"Slots" are now called placeholders**, in the app and on the catalog's web pages: a placeholder names what a connection needs (a credential, a network or a jump host), and each person binds it to their own; the catalog never holds the secret. Placeholders every space can use are listed under **All spaces**. Only the wording changed: existing bindings, catalogs and older apps are unaffected.
- **Access to a single connection** (catalog servers from protocol revision 23): when a catalog manager gives you write access to one connection, you can edit it and its forwards for everyone, even inside a folder you only read or see as an outline. Moving or deleting it stays with the folder's writers.
- **Suggest a change to a catalog record you can only read**: the connection or folder editor offers **Suggest a change** next to My settings. Edit the record as a writer would, add a note, and the change goes to the folder's writers, who accept or reject it on the catalog's web page; an accepted one reaches everyone with the next sync. Your open suggestions show in the editor with **Withdraw**. Needs a catalog server from protocol revision 7.
- **Bitwarden placeholders are mapped as soon as you add your Bitwarden / Vaultwarden server**: signing in to a catalog first and adding the server afterwards left them unbound until the next background sync.
- Saving a catalog record no longer sends "no colour" along with every change when the record has no colour of its own.
- Editing a catalog record for everyone: a sync while the editor was open no longer reports "someone saved this record since you opened it" for changes you did not make; a change of yours to the documentation or the icon still shows a real conflict instead of overwriting the other writer.
- Signing in to a catalog whose seats are all taken shows the server's message, as a refresh already did (catalog servers from revision 26 can refuse the sign-in itself).
- **Getting started with a catalog**: right after you connect one (with the browser or a code), Settings -> Catalogs opens on it with a short list: how many connections and folders it shares with you, which placeholders are left to bind, and **Open its connections**. Adding a catalog with a code used to leave its folders and placeholders hidden until you left the page and came back. The code field also takes the whole `ssh-tool://` link from the catalog's web page.
- **Make a credential, a jump host or a network profile where a placeholder asks for one**: the connect dialog and Settings -> Catalogs have **New credential...** (also in the connection's editor), **New jump host...** and **New network profile...** next to the picker, named after the placeholder: in Settings and the editor it is bound as soon as it is saved, in the connect dialog it is picked and bound with the dialog's Bind buttons. A new jump host is a connection of your own at the top of your tree (address as `user@host:port`, a credential optional or made right there); the catalog does not get it. The network profile dialog takes a WireGuard config, pasted or loaded from a `.conf` file; **Other VPN types...** opens Settings -> Network profiles on a new profile with the name filled in. "Add one first" used to close the dialog and leave you on an empty Credentials page.
- **The connect dialog says what is missing**: with a placeholder still to pick it names it instead of a silently disabled button, and **Bind picked** keeps what you chose (say, your credential while the VPN profile is not set up yet) for the next connect.
- **An unbound jump host or network placeholder is named in the Path** (`your-bastion (not bound)`, dashed): it showed as "(deleted connection)" or "missing profile", the tree's tooltip and filter said the same. A click opens it in Settings -> Catalogs to bind.
- **The catalog's documentation of a folder or connection** has its own full-width section in the editor, instead of sitting inside the small "From the catalog" box.
- Your open suggestions show the values you suggested (`Port: 2223`), not only which fields.
- Settings -> Catalogs links to the catalog server's releases (packages, binaries) while no catalog is attached, next to who to ask for an address.
- The page your browser shows after a catalog sign-in is a small card in light or dark ("Authorization received, return to ssh-tool") instead of one line of plain text.
- **Open in Bitwarden** on a placeholder backed by a Bitwarden / Vaultwarden item, in Settings -> Catalogs and in the connect dialog, when the catalog's operator has set a link for it: the item opens in the team's web vault with your own account, for example to ask for access. Only https links open; a change of the link reaches the app on the next sync.

### Dynamic inventory
- **Remember a username and credential per host**, without pinning it: **Use different credential...** has **Remember the credential and username for this host**, and the username prompt offers **Remember for <host>** (on by default). They are stored after a connect that works, win over the folder's settings, show in the host's detail pane with **Forget**, and survive refreshes; a host the provider stops listing loses them.

### Network profiles
- **NetBird peers as a dynamic folder**: New dynamic folder -> **NetBird peers** lists the peers your NetBird profile can reach, without an API token (the NetBird plugin reports its network map). Connections go to the peer's NetBird IP through that profile; the list updates while the tunnel is up and the last one stays while it is down. Needs the NetBird plugin `netbird-v1.10` or newer.
- **NetBird SSH**: a peer running NetBird's SSH server connects with your NetBird login instead of a key: the connect opens the NetBird login in the browser once and sends the token as the SSH password, later connects reuse it while it is fresh or renewable. A server started with `--disable-ssh-auth` needs no credential at all. Its NetBird-published host key is trusted without a prompt. Needs the NetBird plugin `netbird-v1.10` or newer.
- **A WireGuard profile up on your other machine now offers the take-over everywhere**: connecting to a dynamic inventory host (double-click in the tree, Ctrl+K) and Connect on a network profile asked nothing and failed with a plain "not reachable"; they now show the same "Network profile in use" dialog (Take over / Connect anyway) as saved connections.
- A catalog behind such a profile no longer fails with a raw error on every background sync, and never asks: its state says the profile is in use on the other machine, and **Sync now** offers the take-over.

### Terminal
- **Progress on the tab**: a program that reports progress (OSC 9;4, as ConEmu and Windows Terminal read it) shows a spinner or a filling ring on its tab, yellow when paused and red on an error, and a dot after it finishes in a tab you were not looking at, until you open it. Claude Code gets the same from the working / resting mark it puts in the terminal title, in any shell, WSL or SSH session.
- **Notifications from programs**: OSC 9 (iTerm2) and OSC 777 `notify` (urxvt, Ghostty) post an OS notification while the app is in the background, at most one every few seconds per terminal. Claude Code uses this when it has been waiting for your input for a minute.

### Interface
- **Settings -> Notifications**: the desktop notification switch moved here from LLM (MCP) access, with a switch per kind under it: connection prompts, LLM (MCP) approvals, session sharing, programs in the terminal and updates. Your current setting carries over, and every kind starts on.

### Install
- **Unattended install for Intune and other deployment tools**: `ssh-tool.exe --install` makes the per-user install (as the in-app "Add to the Start Menu" offer: `%LOCALAPPDATA%\Programs\ssh-tool`, Start menu entry) without a window and exits with 0 or 1; it also registers the `ssh-tool://` link handler for catalog links (`--no-url-handler` leaves it out). `--uninstall` removes it again and keeps your data. A per-user install now also shows in Windows' Installed apps, with its version for detection rules, kept current by in-app updates. The user guide has the Intune settings. The same options work on Linux.

### First start
- **A new profile starts with an empty tree** that offers **New connection**, **Import from another tool** and **Connect a team catalog**. The Personal / Work / Imported folders it used to create were clutter, above all next to a catalog. Existing trees are unchanged.
- The offer to add ssh-tool to the Start Menu (or your applications menu) no longer comes while the tree is empty (as on a first start, right after the vault is created); it waits for a start with a connection or a catalog.
- The tree's tag filter starts folded; it remembers when you open it.
- Settings -> About links to the user guide, this version's release notes, the website, the VPN plugins and a private security report (the repository now has a security policy).
- **?** in the top bar is now **Help**: links to the user guide, what's new and reporting a problem, above the keyboard shortcuts.
- Settings opens on Appearance the first time, the top of its list, instead of Terminal.
- The password strength tips take one line while you type (**+N more** shows the rest): the list grew with every key and moved the Create button away from the pointer.

### Fixes
- **An empty jump hop no longer dials this machine**: a hop added to a jump chain and saved without a host made the connection try `localhost:22` and fail with a plain "not reachable", and the connection's Path did not show the hop. Such a hop now shows as a red "empty hop" in the Path and in the chain editor, saving refuses it, and connecting says which hop has no host.
- **Escape answers the LLM (MCP) approval dialogs with Deny**: the connect, run, type, download, facts and plan approvals left the keyboard with the terminal behind them, so Escape went to that session and the dialog stayed open. The dialog now takes the keyboard while it is open, with Deny focused.
- **Credentials from Bitwarden / Vaultwarden, Infisical and KeePass made on your other machine work here**: server and database registrations stay on each machine while credentials travel with profile sync, so a credential made on one machine failed on the other with "server not found" or "database not found", even with the same server or file registered. The app now uses the registered server or database that holds the item.
- **The log file is written again on Windows**: `%APPDATA%\ssh-tool\logs\app.log` stayed empty when the app was started normally (from the Start menu or a shortcut), because a failed write to the missing console stopped the line before it reached the file.

## [1.3.0] - Shared catalogs, security fixes for MCP, import and session sharing

Shared catalogs: a connection tree your team shares from a self-hosted catalog server, kept in step on every machine, with each person's own credentials. Security fixes from an audit of the LLM (MCP) access, archive import and session sharing: each closes a way an untrusted input got more authority than the UI promised. Also: a VPN that needs a one-time code no longer asks for it again and again while you are away, the MCP session tools work from Claude Desktop again, and Bitwarden items saved by newer clients open.

### Shared catalogs
- **Attach a catalog** (Settings -> Catalogs): sign in through your browser, or add it with a code from the catalog's web page (also in the Android app). Its folders, connections and port forwards appear under the catalog's root folder and follow it on every sync. The catalog server is a separate self-hosted service and not open source at this time; ssh-tool is the client.
- **Your own credentials stay yours**: a credential from your vault and a network (VPN) profile are never sent. Colleagues set their own under My settings on a catalog folder or connection, like any other setting; without one the connection asks for the user name and password. Only a Bitwarden / Vaultwarden item or opkssh goes, as a slot each colleague with access gets by themselves, or binds once in a dialog on the first connect or from the connection's editor. Settings -> Catalogs lists the slots still to bind first and keeps the bound ones behind a filter.
- **My settings vs the catalog record**: what you change on a catalog connection stays yours (port, username, notes, tags, icon) and can be reset. Writers edit the record itself for everyone, with a field-by-field view when someone saved first, and an offer to set a credential on the folder instead of each connection.
- **Publish a folder or a single connection** into a catalog (right-click, or drag it onto a catalog folder): choose what to send (user names included), review every free-text value first, and keep your own vault credentials, VPN profiles and anything else local. A bastion outside the folder goes as a copy in it and one from a dynamic inventory as a bastion record made from its address (either can be left out), while you keep jumping through your own; uploaded icon images go to the catalog's image store.
- **Leave a catalog** and keep its connections as a local folder, or copy part of it to your own connections. Records that left the catalog stay in your tree until you keep or delete them.
- Catalog connections travel with profile sync and backups; an older app sharing your sync profile does not see them and leaves them alone.
- **Save as connection** on a dynamic inventory host makes a fixed connection from what it resolves to now, and can point the jump hosts that use it at the new one.
- **Publish asks where when it does not know**: the target starts at the one you used last on this machine, else at the top level (a new space) when you may create one, else empty until you choose. Before, it started at the first folder by name, which is some customer's folder.
- **Show only the catalog folders you work with**: Settings -> Catalogs lists the catalog's folders with a tick for each one shown in your tree, and **Hide in my tree** on a catalog folder does the same from the tree. Hidden folders leave the tree, search and Quick Connect on all your machines and keep syncing; ticking them brings them back.
- **Match my connections** (Settings -> Catalogs): if you had these hosts before the catalog, pair your own connections with the catalog's by host and port (the user name decides between several; you pick when that is not enough). Matching moves what was yours onto the catalog connection: credential (an unbound slot gets bound once for everyone using it), user, network, jump host, database and Kafka logins, settings the catalog leaves unset, notes and icon where it has none, saved passwords, favourites, forwards (one the catalog also has keeps your local port and bookmarks), workspaces, snippets and jump references. A value every connection of a catalog folder shares goes on the folder. Your copies are not deleted: they move to "Matched to <catalog>" and keep working. The dialog groups the pairs by catalog folder with a tick per folder, and **Undo last match** puts it all back.
- **Publish preview lists each connection under its own folder**: "What goes" showed the folders first and the connections after them, so with subfolders the connections looked as if they sat in the last folder listed.
- **"Slots to bind" counts only what is still missing**: a slot every connection using it covers with your own value under My settings shows as "covered by My settings" and no longer keeps the catalog's warning chip up.
- **A catalog out of reach is a status bar issue, not a toast**: when the catalog server cannot be reached (VPN down, working from home), the catalog shows under the issues badge for as long as it lasts and drops off with the next good sync; its connections keep working as last synced. A dead session still gets one toast, since it needs you to sign in.
- **A catalog can have its own icon**: when the catalog server sets one (catalog protocol revision 5), it shows next to the catalog's name in Settings -> Catalogs and on its folder in the tree, already before you sign in. Without one nothing changes.
- **Move catalog records by dragging**: a writer can drag a catalog folder or connection onto another folder of the same catalog, or a folder onto the catalog's top to make it a space. The move was there, but catalog rows could not be picked up.
- **The Delete key on a catalog record** does what its menu does: "Delete for everyone" (with that confirmation) for a writer, the local delete for a record that left its catalog, and otherwise a note that it cannot be deleted. Before, it opened the plain delete prompt, which then failed.
- **Duplicate in the catalog**: writers can duplicate a catalog connection in its folder with the same settings, slots and forwards, entering only the new name and address.
- **A catalog behind a VPN**: a catalog can go through a network profile (Network, when you add it or under Edit). Sync now, sign-in, publish and your edits may bring the VPN up; the background sync only uses it when it is already up, and otherwise the catalog shows "waits for VPN" instead of a sync error.
- **Open in ssh-tool** on the catalog's web page selects that connection, folder or slot in the app, syncing first when needed. A link never connects or runs anything; for a catalog this app is not attached to, it offers the catalog's connect page.
- **Shared bookmarks on catalog forwards** (catalog servers from protocol revision 6): a catalog forward shows the bookmarks its record shares next to your own, and writers edit them under **Catalog record**. Your own bookmarks and their tree pins stay yours. Publishing sends a forward's bookmarks only when you tick **Forward bookmarks** (off by default), and lists their addresses in the free-text review. A bookmark with a `{port}` placeholder can be shared from revision 9.
- Publishing keeps private Vaultwarden / Bitwarden items out on request: untick shared sources in "What to send", or a single credential in the review. If the folder changes after you reviewed it, the publish stops and shows the new review.
- A catalog link (`ssh-tool://`) only fills in the enrollment form; nothing contacts the server it names until you click Check.
- **Catalog seats full**: when every licensed seat of a catalog is taken, the app keeps you signed in and tries again on the next sync, showing the catalog's own message, instead of signing you out; adding a catalog with a code shows that message too instead of calling the code invalid.
- **Match my connections** removes the local folders your copies leave empty (Remove folders left empty, on by default; Undo brings them back), so the old tree does not stay behind as empty folders.
- **No colour of your own on a catalog row**: picking no colour under My settings on a catalog connection or folder now clears the catalog's colour for you; before, it fell back to the catalog's colour.
- **Slots for the whole catalog** (catalog servers from protocol revision 12): an admin publishing several spaces that use the same opkssh or Bitwarden item gets one slot for all of them instead of one per space; the publish moves an existing slot of another space to the catalog level and reuses it, and new slots can be made catalog-wide. Colleagues bind it once.
- **Matched copies no longer show twice in search**. The copies Match my connections parks in "Matched to <catalog>" are left out of tree search and Ctrl+K, so a host comes up once, as the catalog connection. The folder stays in the tree with a note on what it holds.

### Interface
- **Context menus no longer swallow the next click**: a click outside an open menu (on a tab, the toolbar, the title bar) now does what it clicks. Before, it only closed the menu, and on the title-bar tabs on Windows it did not even do that.
- **Export dialog says what goes in**: the options are now ticked for what the export includes (notes, tags, colour tags, icons, local shells, a connection's own credential link), instead of "Leave out of the export" boxes you ticked to remove something. The defaults are the same.
- **Drag a tab into a window that is already open**: a tab dragged from the main window (or from one detached window to another) onto an open detached window now moves there. Before, it always opened a new window, so a tab could not be moved to the window on the other screen by dragging. Dropped anywhere else outside, it still opens a new window.
- **Pickers in dialogs show their whole list**: the searchable picker (a Bitwarden, Vaultwarden or KeePass item when creating a credential, and the other searchable lists) was cut off at the edge of a dialog that scrolls, showing only "(inherit)". It now opens over the dialog, and upward when there is more room above.
- **Settings -> External secrets and Catalogs follow the theme**: their buttons and fields had the browser's own look, which stood out in the light theme. The catalog's header in the connection pane no longer has its button sitting on the divider line.


### LLM (MCP) access
- **Claude Desktop can run commands again**: in its local agent mode Claude Desktop drops a tool argument named `session_id`, so `run`, `read_terminal` and the other session tools failed with "session_id missing". They now take `session` (the old name still works, Claude Code is unaffected).
- **A refused tool call says what arrived**: when a tool's arguments do not fit (one MCP client was reported to lose them), the error and the app log name the argument keys and their types that came in, never their values, so the cause can be seen.
- **type_into_terminal never presses Enter**: text with a newline or any other control character is now refused. Before, a carriage return in the text submitted the command at once, so the "review it and press Enter yourself" step could be skipped, and under *read + run (YOLO)* that also bypassed the prompt for dangerous commands.
- **`ip` read-only check is an allowlist**: abbreviated write commands such as `ip r d default` or `ip link c dev eth0 down` were treated as read-only and ran without approval. Now `ip` runs without a prompt only with no command (the default listing) or with `show`, `list`, `lst`, `get` or `help`; everything else, abbreviated `show` included, asks first.

### Import
- **Archive credential references no longer bind to your existing credentials by default**: an archive could name the id of a credential already in your store and point a connection or a Proxmox dynamic folder it adds at it, sending that password or API token to a host of its choosing. Such references (login, jump host, TOTP, Kafka and database credentials) are now dropped, jump hops through one of your hosts are cleared, an archive folder matching one of yours that passes a credential down is imported as a new folder instead of merged, and Overwrite leaves alone every connection or folder that holds or passes down credentials (importing the archive's version as a new row), unless you tick the new **Link to existing credentials** option, meant for re-importing your own export. The dry run also warns when the **Import into** folder passes a credential down to the imported connections. With the option on, Apply needs a current dry run. The dry run lists which credentials would be linked or were left out.
- The dry run now lists every connection an **Overwrite** import points at a different host or port, since such a row keeps its saved password unless the archive restores one; warnings are shown in the preview, not only after applying.
- Argon2 parameters read from an archive or a vault file are range-checked before deriving a key. Zero values used to fail the import and a huge memory value could crash the app.

### opkssh
- **opkssh 0.20.0** (OpenPubkey 0.30.1): upstream security fixes, among them a refreshed ID token whose signature was not checked under the `OIDC_REFRESHED` policy and a group policy parsing edge case.

### VPN
- **No more login prompts every two minutes while you are away**: when a VPN session that needs a typed one-time code (or a push) expired with a Kafka or Database tab open through it, the tab kept reconnecting in the background and every try started a new VPN login with a new prompt, all night long. A tunnel's own reconnects did the same. Now a login started in the background that does not finish puts the profile on hold, as the app proxy already did: background connections through it fail at once, you get one notice, and everything resumes when you connect the profile or open a connection through it.

### Plugins
- **The plugin update toast opens cards with the Update button**: with Settings already open on Network profiles, clicking the toast showed the cards read before the update came out, without the button, until you left the section and came back. The cards are now read again when the toast opens them and whenever the background check finds a new plugin release.

### Session sharing
- **Join code per connection**: the guest page shows a fresh code for each connection, and the approval prompt shows the code of that request, so you allow only the request your guest reads to you. The four words compared before were the certificate fingerprint, the same for everyone holding the link, so they could not tell your guest apart from someone else. The share dialog now gives the certificate SHA-256 to send your guest, who checks it in the browser's certificate details; the words on the guest page cannot detect an intercepted connection by themselves, and the user guide no longer says they do.

### Bitwarden / Vaultwarden
- **The item list no longer comes up empty when an item sits in two collections**. Such an item is listed under both collections, and the duplicate broke the item dropdown in "New credential" and the search results of the picker on a connection.
- **Items saved by newer Bitwarden clients open**. Such items carry their own encryption key; they showed as `<locked>` with no fields and could not be used. They now list and resolve like any other item.
- **Items in the trash are no longer offered in the picker**. A credential that already points at one keeps working until the trash is emptied.

### Shared catalogs and profile sync
- **A build started from a WSL folder is the same machine as the installed app** (Windows). It derived its machine id from the WSL distribution's machine-id file, so it asked for a new catalog sign-in (one more device row in the catalog) and saw this machine's own VPN profile as "active on another machine". The installed app started from the Start menu or a shortcut keeps its id; started from a Unix-style shell (Git Bash, MSYS2) it now gets that same id too, so such a launch signs in to a catalog once more. An auto-unlock file or a pending restore sealed under the old id still opens.

## [1.2.1] - No edge resize on a maximised window

A bugfix release for the compact title bar: a maximised or fullscreen window no longer offers to resize at its edges.

### Window
- **Compact title bar: a maximised or fullscreen window has inert edges** ([#45](https://github.com/fpenezic/ssh-tool/issues/45)). The mouse cursor turned into a resize arrow at the window edges (Windows), and on Linux (KDE, Wayland) dragging an edge resized the window off its maximised size. Edge resize now comes back only after the window is restored.

## [1.2.0] - Spreadsheet-like Database grid, VPN DNS domains, Kafka last N in topic

The Database grid works more like a spreadsheet: edit cells in place, select and copy blocks of cells straight into Excel or Teams, right-click menus on cells and in the tree, and export a whole table to CSV or JSON. The app proxy routes names by the VPNs' DNS domains, the Kafka consumer can show the newest records of a whole topic, the UI font size now means the text size, and the user guide has step-by-step How-to recipes.

### Appearance
- **UI font size means the text size**: the number in Settings > Appearance is now the size of the main text, and field labels, badges and titles are one step smaller or larger than it instead of a dozen fractions of it, with nothing under 10px. At 11, labels and notes that were 8 to 9px are now 10px. Text fields, selects and buttons in Settings share one height that grows with the font.
- On / off options in Settings are switches, like the App proxy one; option cards put the radio or switch beside the title instead of on a line of its own; a section heading inside a card no longer renders larger than the card's own title.
- **Disable WebGL renderer** in Settings > Terminal is now **GPU rendering (WebGL)** and reads the positive way round: off (the default, as before) draws with canvas, on draws new tabs on the graphics card. The stored setting is unchanged, so nothing flips on upgrade. On Android terminal tabs always use canvas.

### Connection tree
- The tree filter's placeholder says it matches tags too, as it always has.
- **Quick palette (Ctrl+K)**: with hosts marked (Ctrl+Enter), Enter on a host that is not marked opens it together with the marked ones; it used to open only the marked ones, so the last host picked was left out. The footer says "+ this" when it will be added.
- **Filtering a large tree is several times faster**: with 1000 connections the first letter typed takes about a third of the time it did and narrowing to a few folders about a tenth; typing a word applies the filter once after a short pause instead of after every letter. The tree looks up folders and connections by id instead of scanning the whole list for every row.

### Network profiles
- **The app proxy routes by DNS domain**: a name in a VPN's domain goes through that VPN as a name and is resolved by its DNS, so `db1.prod.example.com` works through the proxy even when this machine cannot resolve it. The domains come from the server (search domains from OpenConnect, OpenVPN and Check Point, split DNS from OpenConnect) and from **Extra DNS domains** on the profile's Proxy tab; the longest one wins. A short name this machine cannot resolve (`db1`) is tried in the VPN's search domains. **Which VPN for...** names the domain.
- NetBird and Tailscale profiles remember what their plugin reports about the tunnel, like OpenConnect and OpenVPN: with NetBird plugin 1.7 or later (on NetBird 0.82) that is the NetBird DNS domain and the nameserver groups' domains, so names in them route through the app proxy with nothing added by hand.
- The NetBird setup key field takes the whole `netbird up --management-url ... --setup-key ...` command the dashboard shows when adding a peer and keeps just the key (filling an empty Management URL); a personal access token (`nbp_...`) is refused at once instead of failing as "setup key is invalid" after a minute.
- The app proxy's summary counts each VPN's DNS domains next to its networks, so a VPN reached by domain only (NetBird without network routes) is listed too.
- A connection on an auto-mode profile whose plugin is not installed says so: the host was reachable directly, so the connect went ahead without the VPN and gave no hint the profile could never bring its tunnel up. A warning now shows once per profile while the app runs; click it to open the profile and install the plugin.
- Changing a profile's local proxy to a port that is already taken keeps the proxy listening on its old port; before, it stopped listening until the app restarted, while the profile still showed it on.
- **A DNS domain added by hand beats one a VPN server pushed** on another profile, whatever their lengths: with `example.com` added on B and `vpn.example.com` pushed by A's gateway, `db1.vpn.example.com` now goes to B until `vpn.example.com` is added by hand on A. A server can push any domain, even another customer's. Domains of different profiles that claim the same names are listed under the app proxy's summary as overlaps, and **Which VPN for...** says when a hand-added domain won.
- The NetBird setup key hint says a reusable key is always needed (every tunnel start registers the machine again), not only for a synced profile.
- A WireGuard config whose `DNS` line also names search domains, as `wg-quick` allows (`DNS = 10.0.0.53, corp.example.com`), was refused as a bad DNS address. The names are now search domains: a short name like `db1` is tried in them inside the tunnel (the next one only when the name does not exist), and the app proxy routes names in them through the profile as if they were added by hand. A mistyped resolver address is still refused rather than taken for a domain.

### Database
- A folder's list of databases shows and can be edited with the folder's own Database switch off, so it can list prod / stage for the connections under it that turn the Database on, without turning it on for all of them.
- **Edit cells in place** in a table's Data view (SQL engines, not on a read-only connection): double-click, F2 or Enter types into the cell itself; Enter keeps the value and moves down, Tab moves right, Esc drops it. Long and multi-line values still open in the pane below, and Shift+Enter opens it for any cell.
- **Changed cells stay visible**: a yellow mark in the cell's corner, the row number in yellow and the old value on hover, also while the cell is picked (its blue used to hide the yellow).
- **Select and copy blocks of cells**: Shift+click, Shift+arrows, a drag, a click on `#` for rows, Ctrl+A. Ctrl+C copies them as a table that Excel splits into cells and Teams / Outlook paste as a table.
- **Right-click on a cell**: Edit, Set NULL, Revert the change, Open value, Copy value (or the selected block), Copy with headers, Copy as Markdown, Copy as WHERE, and in a table's Data view Copy as INSERT / DELETE of the selected rows (Copy as SQL above the grid takes the selection too; INSERT carries the changed values, DELETE matches the rows as they are on the server).
- **Right-click in the tree**: open a table's Data, Structure or DDL, New query, Count rows, Copy name, Copy DDL, Export to CSV / JSON, ER diagram; New query, Copy name and Refresh tables on a database.
- **Export a whole table** to CSV or JSON (SQL engines and ClickHouse), read 10000 rows at a time with a progress bar and Stop, not only the page shown.
- Script no longer asks to drop the edits it has just put into the query tab.
- Adding a database to a connection's list no longer turns the Query timeout field red: an empty new entry is its own error (Save says it needs a name), not the timeout's.
- **Read-only connections refuse more**: an OpenSearch / Elasticsearch POST whose path a proxy in front of the server could rewrite into another endpoint (`.` or `..` segments, `;`, `//`, encoded slashes: `/logs/_search/../_delete_by_query` is a delete there); PostgreSQL `EXPLAIN (ANALYSE) ...`, the British spelling, and `EXPLAIN ("analyze") ...` with the option quoted, both of which run the statement (they also count as writes for the sensitive-connection confirm); on SQL Server `SETUSER`, `RAISERROR`, `WAITFOR` and `CHECKPOINT`; on Oracle and Db2 `seq."NEXTVAL"` written as a quoted name; on Redis and Valkey `CONFIG GET` patterns that can match a password setting (`CONFIG GET *`, any `[...]` pattern), `ACL LIST` and `ACL GETUSER`, whose replies carry passwords or their hashes.
- JSON export of a result with two columns of one name keeps both values: the repeat is named `name (2)` (it used to keep only the last one).

### Kafka
- **Stop at end no longer hangs on a busy transactional topic**: a partition whose end offset is a transaction commit marker never delivers that offset, and the 5 second idle rule that ends the read was reset by records arriving in other partitions, so the consumer could keep running. Only records still below an end count now.
- **Last N in topic**: a consumer start point that shows the newest N records of the topic as a whole, by record time, oldest first, instead of the last N of every partition. It reads the last N offsets of each partition, keeps the newest N records and shows them once every partition is read (or after 5 seconds with nothing more from the ones still being read: a very slow partition misses the pick, and what it sends later follows the pick as if new); without stop at end it then follows new records. A record limit keeps the newest of the pick and ends the read when reached; the pick also stays within the consumer's buffer (records and bytes), so very large records can make it shorter than N. Compacted or transactional partitions hold fewer records than offsets in that window, so the pick can be shorter than N. The MCP `kafka_consume` tool takes it as `from=newest`; a consumer group cannot be reset to it.

### Audit log
- Audit events a restored older backup brought back into the main store moved to the audit log only when the audit log was empty; otherwise they stayed in the main store, out of the audit view and its purge, and travelled with backups and sync. They move on the next start now, without duplicating events already there.

### Documentation
- **How-to recipes** in the user guide and on the wiki: a host behind a VPN and a jump host with opkssh, Kafka or a database read-only for production, a GitLab CI job into customer networks, moving from RDM / MobaXterm / PuTTY, secrets and one-time codes from KeePass / Bitwarden / Infisical, one profile on two computers with backups, and sharing a session with a colleague or an AI assistant.
- The Settings chapter follows the app's Settings groups and covers every section; stale "not in the app yet" items and Settings paths are fixed.

## [1.1.0] - Database tab grows up: Db2, foreign keys, ER diagram

The Database tab grows up: IBM Db2, foreign keys to follow both ways, an ER diagram of a schema, filter and sort on the server, cell edits that become an UPDATE script, Explain, a Sessions view, a query timeout, database lists on folders, and a tab that turns red when its server stops answering. An experimental compact title bar gives terminals one more row, dragging tabs back from detached windows works every time, and a VPN login with a push second factor no longer repeats itself through a proxy. Plus fixes in the network profiles and on Android.

### opkssh
- opkssh is updated to 0.19.2 (openpubkey 0.30.0): a provider whose key set holds one key that cannot be read no longer breaks the login (hello.coop failed with "Ed25519: invalid key algorithm"), Ed25519 ID tokens verify again, and token keys are checked more strictly (a token must use the algorithm its key is published for).

### Database
- **Referenced by**: pick a row in a table's Data view and see which tables point at it and how many of their rows, a click away (same breadcrumb as following a key). A column in several foreign keys asks which one to follow.
- **Filter and sort on the server** in a table's Data view: conditions on columns (`=`, `<>`, `<`, `>`, `LIKE`, `IS NULL` and the rest) and a header click sort the whole table, not just the page shown.
- **Copy as SQL**: the picked row or the page as `INSERT` or `DELETE` statements in the engine's syntax.
- **Edit cells** in the Data view: changed cells collect into an `UPDATE` script that opens in a query tab to read and run; nothing is sent by itself.
- **Explain** in query tabs (PostgreSQL, MySQL / MariaDB): the statement's plan as a tree with cost, rows and conditions.
- Query tabs complete **column names** of the tables a script uses, after the table's name or alias.
- **Sessions**: the server's sessions (who runs what, for how long, waiting on what, blocked by whom), with Stop statement and End session; audited, refused on read-only connections.
- **ER diagram** of a schema (PostgreSQL, MySQL / MariaDB, Oracle, SQL Server, Db2): tables with their key columns and the foreign keys between them, laid out by who references whom; move boxes, zoom, find a table, open it with a double-click.
- A Database tab (and its row in the tree) is green only while the server answers: it is checked every 20 seconds and turns red when it stops, back to green when it answers again. Before, it stayed green after the server went away until something was clicked.
- **Database lists on folders**: the databases listed under a connection (prod, stage, another login) can be set on a folder, and every connection under it lists them; a connection can hide one, give it its own login or make it the default.
- **Query timeout** setting for Database tabs (inherited like the other Database settings): a statement that runs longer is stopped on the server, as Stop does.
- **Follow foreign keys** in a table's Data view (PostgreSQL, MySQL / MariaDB, Oracle, SQL Server, Db2): a link in a foreign key cell opens the row it references, in the same tab, with a breadcrumb of the path and **Back**. Composite keys follow all their columns.
- **IBM Db2** joins the Database tab: Db2 for Linux, UNIX and Windows over its own DRDA protocol, with a pure-Go driver (no IBM client to install), through the connection's SSH session like the other engines. The tree lists the schemas of the database you connect to, with tables, views and materialized query tables, their columns, keys, indexes and foreign keys; query tabs run SQL and SQL PL blocks (ended by `@` on a line of its own), and read-only mode sends only `SELECT`, `WITH` and `VALUES` and rolls each run back.

### Window
- New experimental **Compact title bar** (Settings -> Appearance -> Window, off by default, applies after a restart): the system title bar goes and the tab bar takes its place, in the main window and in detached windows, so terminals get one more row. Drag the empty part of the bar to move the window and double-click it to maximise; Windows and Linux get minimise / maximise / close at the right end, macOS keeps its traffic lights. The bar keeps working while a dialog is open (tcpdump, logs, a confirmation): it stays above the dialog's shade, so the window still moves, snaps and maximises, as with the system title bar. A maximised window comes back to full size after a display goes away and returns (a KVM switch, a dock); before, it stayed at the other screen's size.
- Dragging a tab out of a detached window back into the main window redocks it reliably, and it can be dropped anywhere in the main window, not just on the tab bar. Before, it worked only some of the time.
- Redocking one tab of a detached window that holds several keeps the others there; before, the whole window closed and its other tabs vanished from view. A tab can also be redocked onto a main window that has no tabs left.
- A VNC console tab survives being detached or redocked; before, the move closed the console and the new window showed "VNC session not found".

### Network profiles
- A VPN login that a program started through a proxy (a database tool retrying after the computer woke up) and that did not finish is no longer tried again by the next connection: with a Duo push second factor every retry sent another push, one every couple of minutes. Connections through the proxy are refused at once until you press **Connect** on the profile, and a notification says so.
- A profile's separate proxy that is started with the app listens on `127.0.0.1` even when its stored settings name no address; one written outside the app (an import, a hand edit) listened on every interface.
- Opening the Settings tab of an OpenConnect (AnyConnect and the others), OpenVPN or Check Point profile no longer asks about unsaved changes on the way out when nothing was edited.
- **Resume** on a paused profile no longer connects the VPN by itself: the tunnel comes up with the next connection through it, or with Connect. Pause and Resume explain what they do in a tooltip, also on a profile that is down (Pause there sends connections direct instead of bringing the tunnel up).

- A VPN profile's separate proxy no longer starts on port 1080, which the app proxy holds by default: it takes the first free port from 1081 up (saved, so a client set up with it keeps working). A port that is taken now says so, instead of a raw socket error.

### Small fixes
- The on / off switches (App proxy, VNC, Kafka, Database and the others) had no knob in the off position, only a grey bar.
- Server status no longer lists read-only images with no free space as full disks: in WSL the kernel tools image (`/usr/lib/linux-tools/...`) showed as 100% used, inodes included. WSL's driver share (`/usr/lib/wsl/drivers`, the same Windows drive as `/mnt/c`) is no longer listed twice. A read-only disk with room left still shows.
- Esc answers Cancel / Stay in a confirmation (unsaved changes and the others) wherever the focus is; before, it did nothing when the click that opened it had left the focus behind the dialog.

### Android
- 1.0.0 and 1.0.1 could not be installed over a 0.x version ("package conflicts" / downgrade): their APKs carried a lower internal version number than 0.119. Fixed; this release installs over any earlier one.

## [1.0.1] - Sharper terminal on Linux, go-jose security fix

A patch release: the Linux terminal no longer cuts letters with WebGL off, the file browser shows local times, and go-jose gets a security fix.

### Security
- go-jose updated from 4.1.4 to 4.1.6, which fixes GHSA-mgcc-cww5-fp2q: in 4.1.4 a JWK set with a crafted RSA key could make parsing hang (go-jose is used by the opkssh sign-in).

### Small fixes
- Terminal on Linux: with WebGL off, letters were sometimes cut at the same columns on every row ("root" shown as "roct"). The terminal is still aligned to whole pixels (which keeps the block cursor from leaving a line behind), but without the transform that caused the clipping.
- File browser: the Modified column shows local time, as `ls -l` and the OS file manager do. It showed UTC, an hour or two off in Central Europe.

## [1.0.0] - 1.0 on Wails v3 stable

ssh-tool reaches 1.0 and leaves the 0.x line, now built on Wails v3.0.0 stable. Your store, vault and sync carry over unchanged; this release also brings a round of fixes, mostly around unsaved edits in the editors.

### Platform
- Wails v3.0.0 stable (was beta.34).

### Editors
- Unsaved edits are no longer dropped without a word. Leaving a connection or folder with unsaved changes (a click in the tree, Ctrl+click, a new item), switching editor tabs with a half-edited forward, or switching VPN profiles with unsaved profile settings asks first: **Save**, **Discard** or **Stay**.
- A **Discard** button sits next to Save in the connection and folder editors (and in the "Unsaved changes" line), and on a VPN profile's Settings and Proxy tabs (it replaces Revert). Save is greyed out while nothing changed, in the folder editor too.
- A background tree reload (sync, a refresh) no longer resets an editor that has unsaved changes.
- Turning VNC, Kafka or Database on and off again no longer leaves the connection marked as changed: the switch goes back to inheriting. A switch showing an inherited "on" now turns off on the first click.
- VPN profile, Proxy tab: **Reachable through the app proxy** and **Separate proxy for this VPN only** take effect on the click. Listen address, port and extra networks keep their Save, now with an "Unsaved changes" marker.
- App proxy: an on/off switch next to the title replaces the checkbox at the far right. Listen address and port have Save and Discard, greyed out while nothing changed, and turning the proxy on or off no longer saves a half-typed address with it.
- Browser launcher: Save is greyed out until the path changes, with Discard next to it.
- Credentials: editing a credential joins the unsaved-changes prompt, and Save stays greyed out until something changed. A click on empty space in the credential list, or Esc, clears the selection, the same as in the connection tree.
- Credentials: the expiry date field, the day count and the 30d / 90d / 365d buttons follow the theme instead of the browser's default look.
- Credentials: tags can be edited after creation, and both forms use the same tag field as connections (chips, Enter or comma adds, suggestions from tags already in use).
- New credential: the dialog opens near the top and grows downwards, so the fields and the Create button no longer move under the cursor while the password strength hints appear.
- Sync: the WebDAV, SFTP and Dropbox forms grey out Save until something changed, with Discard and an "Unsaved changes" marker.
- While a save is running, leaving the editor waits ("Wait for the save to finish") instead of offering Save or Discard, the form is locked, and Discard is off; something typed during a save is no longer lost or written back stale. This covers connections, folders, credentials, forwards, bookmarks, VPN profiles and both proxy forms.
- The unsaved-changes prompt cannot be answered by the second click of the double-click that opened it (its Save and Discard need a real mouse movement, a key, or on touch a deliberate tap), Esc answers Stay, Tab stays inside it, and screen readers announce its title and message.
- A click, double-click, Enter or right-click on a tree row, in Quick access or in the palette does nothing more when the prompt is answered with Stay (no connect, no menu on the old selection, no tab switch). Bulk deletes keep the selection on whatever could not be deleted.

### Network profiles
- The profile **Browser** and the app proxy use any address of a name that lies inside the VPN, not only the first one the resolver returns; the profile browser tries the next address when one does not answer.
- Two CI runner extra hosts with the same address but different jump paths are no longer pinned to one of them at random (the same path is still pinned).
- A profile's **Browser** reaches a name that only this machine's hosts file knows (an OpenShift route behind the VPN, say): the address from the hosts file is dialed inside the tunnel, and the browser still sends the name. Before, the name went into the tunnel and failed when the customer's DNS did not know it.

### Navigation
- A **Home** button in the Connections header goes back to the start page (recent connections, workspaces, profiles). **Esc** in the tree does the same (after clearing an active filter). Before, only a click on empty tree space did, and a long tree has none.

### Small fixes
- Database tab, Redis: a malformed `AUTH` with extra words no longer leaves the password in the audit line; key sampling keeps to its limit inside a single SCAN reply and gives up on a stalled read after its time budget; a `SELECT` that succeeded right before Stop is kept for the next query.
- Database tab, ClickHouse: stopping a query that was returning an error reports "query stopped" instead of an empty or partial error.
- Detached windows: the window is recognised in every hash form of its address, so it never offers "Open in a new window" itself.
- Forward form: one Cancel (the header's "+ Add" no longer turns into a second one), no "No forwards yet" under an open form, no stray divider above the list, a description example that fits the kind, the browser-profile note in normal text (orange is kept for "running - restart to apply").
- Placeholders are dimmer and italic, so an example like 127.0.0.1 no longer looks like a typed value.

## [0.119.0] - Oracle and SQL Server, CI runner through VPNs and jump hosts, detached windows

The Database tab now speaks Oracle and Microsoft SQL Server (MSSQL), both with pure-Go drivers: nothing to install next to the app. A GitLab runner can send its jobs through your VPNs and bastions, several customers at once, set up from Settings.

### CI runner

- **GitLab jobs through the VPNs.** Settings -> Network profiles -> **CI runner** runs a GitLab runner in Docker whose jobs reach every VPN marked Reachable through the app proxy, each address through the VPN that carries it, without touching `.gitlab-ci.yml`. Set it up with the GitLab URL and a runner token, or import your existing `config.toml` (cache, image, volumes and extra_hosts are kept; only the docker executor is supported), several `[[runners]]` included. Tokens and cache keys go to the vault and show as `(saved in the vault)`, and the config is copied into the runner container, never written to disk.
- The jobs get their own docker network whose router is the gateway: the VPNs' networks go into the app proxy, everything else (clone, cache, registry, internet) goes out as usual. The GitLab host and an S3 cache stay off the VPNs even when a customer's networks contain them; anything else in a customer's range (a registry, say) can be added under **Never through a VPN**, and **Extra hosts** adds names only a customer's DNS knows.
- The gateway follows the app proxy while the runner runs: VPNs, networks and jump-host connections added later reach its routes within 20 seconds, without a restart or cutting running jobs.
- The runner is per machine: its settings and secrets do not travel with the synced profile, so two machines never run the same runner token. Whether the app proxy listens, and where, is per machine too.
- Start and Stop on its page, **Stop when the vault locks** (on by default, the runner holds its tokens), **Start with the app** once the vault is open, **Logs** for the runner's log, and a status bar segment while it runs. Quitting ssh-tool stops it.
- The earlier recipe, `network_mode = "container:sshtool-gw"` in the runner's own config, never worked for real jobs: the runner gives every job a hostname, which Docker refuses in that mode. Use the CI runner page instead; Copy gateway command stays for other containers.

### App proxy

- **Overlapping networks, decided by you.** When several VPNs carry the same range (two customers with `10.0.0.0/8`), tick the ones that should win under **When networks overlap** and order them; a ticked VPN takes every address its networks contain. An address added by hand on a profile's Proxy tab, or a connection's address, always goes through that profile. This replaces the single "When networks overlap, use" choice, which carries over as the first in the order.
- **Which VPN for...** tells which VPN an address or name would go through, and why.
- **Jump hosts too.** A connection in the tree with a jump host (set on it or its folder, a tree connection or a typed host) is reached through the app proxy the way its terminal connects: its VPN comes up as its mode says, then the jump chain, and the address is opened from the last hop, once you tick **Connections with a jump host**. A CI job or `curl` never sees a key or a password; the bastion must allow TCP forwarding. Open shared bastions (terminals, the app proxy and CI alike) show in the status bar.

### Databases

- **Oracle** (12c and newer): log in to a service name (or `sid:NAME`), browse its schemas, tables, views and materialized views with structure and DDL, and query. PL/SQL blocks keep their semicolons and end at a `/` line as in SQL*Plus; `DBMS_OUTPUT` shows under the block's result. Read-only tabs send `SELECT` / `WITH` only, inside a `SET TRANSACTION READ ONLY` that is rolled back.
- **SQL Server** (and Azure SQL): databases, schemas, tables and views with row counts, structure and a rebuilt DDL; `GO` ends a batch, `PRINT` output and extra result sets are shown, `BEGIN TRAN` holds a transaction across runs with the usual "in transaction" badge. Read-only tabs send a plain `SELECT` / `WITH` only, since SQL Server has no read-only transaction and T-SQL needs no semicolon between statements.
- Both run through the connection's SSH session like the other engines, Stop cancels a running statement and keeps the session, and the LLM bridge (MCP) reaches them the same way.
- What a statement prints (`DBMS_OUTPUT`, `PRINT`) now shows under a result without rows too.

### Network profiles

- The "plugin is not installed" note on a new NetBird, Tailscale, OpenConnect, OpenVPN or Check Point profile now has an **Install it** link that opens the plugin list and flashes that plugin. The list's first row, which held the plugins and the app proxy as **General**, is now **Plugins & proxy**.
- The OpenConnect plugin card showed its engine as `(devel)`; it now reads `0.1.0 (patched)`, the upstream version our patched copy is based on.

### Windows

- **Detached windows come back.** Quitting with tabs in separate windows used to reopen only the main window's tabs; each detached window now reopens as its own window with all its tabs. A window closed by hand or redocked before the quit stays closed.
- **Several tabs to a new window.** With tabs selected (Ctrl / Shift click), **Detach N tabs to a new window** in the tab menu, or dragging them out, takes them all into one window, splits included.
- **Workspaces in their own window.** A workspace's label can be dragged out of the window, and the Workspaces menu has **Open in a new window** for each one; the workspace keeps its frame there and can be saved from it.
- **Detached windows have a status bar** like the main window. Its links to Settings, and a pane's **Edit this connection**, bring the main window forward and open what was asked for there.

### Fixes

- **Edit this connection** (the settings button in a pane's header) did nothing in a detached window, which has no connection tree. It now brings the main window forward with that connection selected and its settings open.
- A detached window's taskbar entry read "ssh-tool"; it now names the window's active tab.

---

## [0.118.0] - Home pane, connect stages and MTU hints

With nothing selected, the Connections view now opens on an overview: recent connections, workspaces, network profiles, fleet findings and the state of vault, sync and backup. A connect shows each step it takes, recognises a stalled key exchange as a likely MTU problem, and a security audit tightened the LLM (MCP) bridge, session sharing and opkssh. macOS gets a build script for the app and the VPN plugins.

### Connections

- **Home pane.** With nothing selected, the right side now shows an overview instead of an empty page: vault, sync, backup and update state, the open issues with their fix, quick connect, recent connections (with the liveness dot when probing is on), workspaces, network profiles with Connect / Disconnect, and per folder what the last facts run found, judged like the health report. Nothing is fetched for it; an empty card says how to fill it.
- The Database and Kafka cards of the **Services** tab fold: a click on the arrow or the title hides the card and leaves a summary (engine and number of databases, Kafka's brokers), so Kafka stays in reach under a host with many databases. The folded state is remembered.
- Esc closes a right-click menu (and the Open button's menu) again, and focus goes back to where it was.
- **Connect shows what it is doing.** A connect started from the tree (double-click, Enter, several hosts at once) now also shows on the Connect button, with its current step and Cancel. The steps now include the network profile ("Checking if the host is reachable directly", "Not reachable directly - starting VPN ...") and a shared bastion. Cancel also stops a connect stuck dialing an address that never answers.
- **MTU problems are recognised.** When the server answers but the key exchange then stalls, the usual sign of an MTU problem on the path, the connect error says so and names what to change: the MTU of the WireGuard or OpenConnect profile it went through, or the jump host's network when it stalled behind one. A hop behind a jump host no longer hangs when that happens, and a shared bastion fails at the connect timeout instead of after 90 seconds.

### Network profiles

- **Backup gateways for OpenConnect profiles.** A profile can list further gateways of the same VPN (FortiClient's remote gateway list, also for the other OpenConnect types). Connect moves to the next one only when a gateway does not answer at all; a rejected login is not tried on the others. Each gateway keeps its own trusted certificate. Needs OpenConnect plugin v1.3 or newer.
- A WireGuard profile with "bind to the physical network" keeps working after the network changes (new DHCP lease, Wi-Fi to Ethernet); it used to stay on the old address until stopped by hand.
- A VPN plugin waiting for a one-time code no longer holds up every other profile, status reads, Stop and quit.
- An auto-mode profile whose VPN is already up connects through it straight away, without first spending up to 3 seconds trying the host directly.
- Network profiles pulled by live sync from another machine show up straight away; until now they appeared only after a restart.
- macOS: Settings - Plugins shows a plugin you built and placed in the plugins folder as installed (with its version and Remove) instead of "not on this platform", and says where to put one. There is still no macOS download. Building the app and the plugins on a Mac, and where the plugins go, is written up in docs/macos.md.
- A paused profile dials as the system routes again (a system VPN and IPv6 included); only the auto-mode probe uses the physical network.

### macOS

- **Build script.** `scripts/macos-build.sh` asks a few questions, then checks the tools, clones and builds the app (the latest release or `main`), installs it into Applications and builds and copies the VPN plugins you pick. Run it again to update. See docs/macos.md.

### Security

- **LLM (MCP) access.** Commands that only look read-only no longer run without approval: `${VAR:=...}` (which can make the shell run code before every later command), `git diff/log/show --output` and `--ext-diff`, `git reflog expire/delete`. The YOLO safety net now also catches quoted or wrapped forms such as `rm -rf "$HOME"`, `/bin/rm -rf /` and `command rm -rf /`.
- **LLM (MCP) access.** A sensitive connection's name (sensitive on the connection or through its folder) no longer shows up in the icon hints the LLM gets. Turning the bridge (or its TCP leg) off now also ends sessions already connected.
- **Session sharing.** A guest approved after the share was stopped can no longer attach. Regenerating the certificate takes effect on the running share, and a guest that cannot keep up no longer stalls the host's terminal.
- **opkssh.** The loopback check for the redirect URI and a plain-http issuer accepts only real loopback addresses (a name like `127.example.com` used to pass).
- **Infisical** and **dynamic folder** API calls fail instead of going out directly when their network profile cannot be used.
- Sync sign-in to Dropbox, OneDrive and Google Drive can no longer be aborted by another web page, and "remember" in the host key dialog pins exactly the key the server presented.

### Fixes

- Quick access lists the connections you opened recently again: since recency became per machine it read an old field that was no longer written. Opening the profile browser no longer counts as a profile change for sync.
- Auto-sync works for Dropbox, OneDrive and Google Drive (it never ran for them), and renaming a credential folder or editing a port forward is pushed by auto-sync.
- Launch in system terminal and Copy ssh command use the jump host's user the app logs in with (also when it comes from the credential), instead of the local user.
- An SSH host or jump host that accepts the connection and then hangs no longer freezes the connect, and Cancel stops it. The host key dialog and login prompts still wait for you.
- An agent credential works with the stock Windows OpenSSH agent (no SSH_AUTH_SOCK needed), and agent connections are no longer left open.
- Several tabs connecting through one bastion: a slow bastion no longer holds up the others, a dropped bastion is reconnected instead of reused, and cancelling one tab no longer fails the rest.
- Bitwarden and KeePass: one slow sync no longer blocks the others or the vault lock; a server saved without a master password says so; attachment names show decrypted.
- Imports: an ssh config `Host *` or `Match` block no longer overwrites the host above it, `Host a b` fills both, and an unresolved `ProxyJump user@host:port` is split properly. RDM: connections without a group land in the chosen folder and out-of-range ports are refused.
- Fleet download with a pattern like `/var/log/*/access.log` keeps every file instead of overwriting same-named ones.
- VNC: two consoles on one host no longer share or leak their SSH tunnels.
- A new tunnel on a port another program holds shows "in use" again; an empty remote file can be edited in the SFTP view; the share guest page shows "Access denied" again when refused.
- A rare crash when a tcpdump or log tail started while another session connected is fixed.
- Windows: the app window gets keyboard focus back when it is activated again, and Tab no longer gets stuck inside the window (Wails v3 beta.34). opkssh libraries updated to v0.19.0.

## [0.117.0] - ClickHouse, OpenSearch and Redis in the Database tab

The Database tab now opens ClickHouse, OpenSearch / Elasticsearch and Redis next to PostgreSQL and MySQL, all through the connection's SSH session. Results can be sorted and searched, and a connection's database and Kafka settings share one Services tab with one Open button.

### Databases

- **Sort and find in results.** A click on a column header sorts the result grid (ascending, descending, back to the server's order; numbers as numbers, NULL last), and Ctrl+F keeps only the rows containing the text, with the matching cells marked. Both work on the rows already fetched - on a table's Data view the page shown - and CSV / JSON export what is shown.
- **ClickHouse** joins PostgreSQL and MySQL / MariaDB in the Database tab, over its HTTP interface (8123, 8443 with TLS) and through the connection's SSH session like the others. Databases with their size, tables, views and materialized views; Data in the table's ORDER BY key, Structure with the primary and sorting keys and the data-skipping indexes, the server's own DDL. Each query tab is a ClickHouse session, so SET and USE carry between runs; Stop kills the query on the server. Read-only tabs run every statement with readonly = 2, which ClickHouse enforces itself. A statement with its own FORMAT comes back as lines, and INSERT reports the rows written.
- **OpenSearch and Elasticsearch** (the Wazuh indexer too) as a Database engine, through the SSH session like the others. The tree lists indices with document counts and sizes, aliases and data streams; Data shows documents with their fields flattened into columns, Structure the mapping, DDL the index's settings, mappings and aliases. Query tabs take Kibana console requests (`GET /logs/_search` and its JSON body) and SQL in one script: hits, `_cat` output and SQL results come back as a grid (SQL paged through the cursor), everything else as pretty-printed JSON. Read-only tabs send only reading requests. A password with no username is sent as an Elasticsearch API key.
- **Redis** (Valkey and KeyDB too) as a Database engine, with a protocol client of its own (no new dependency). The tree lists the numbered databases and, in each, the keys grouped by prefix (`user:*`); Data shows each key's type, TTL, size and a preview of its value. Query tabs run one command per line with redis-cli quoting: hashes, `CONFIG GET` and scores come back as two columns, `INFO` as a table, `SCAN` with its next cursor. Stop breaks off a blocking command. Read-only tabs send only read commands; commands that would take the connection over (`MONITOR`, `SUBSCRIBE`) are refused. Passwords in `AUTH`, `CONFIG SET requirepass` and `ACL SETUSER` are hidden in the audit log.
- **Services tab.** The connection and folder editors hold the database and Kafka settings in one **Services** tab, and the connection header has one **Open** button for them: a click opens the default database (or Kafka on a host without one), its arrow lists every database and Kafka.
- Each database in **Databases on this host** has its own **TLS** setting.
- Output shown a line per row (pretty JSON, a ClickHouse FORMAT) keeps its indentation in the grid.

## [0.116.1] - Sharp terminal text on Windows

A fix for terminal text that could look soft on Windows since v0.114.0.

### Terminal

- Terminal text on Windows is sharp again. Since v0.114.0 a pixel alignment meant for Linux could switch off ClearType for the terminal, depending on the window layout, so the same monitor and scaling looked crisp on one machine and blurry on another.

## [0.116.0] - Databases on a connection

PostgreSQL and MySQL / MariaDB open from the connection that reaches them: databases, tables and their structure, and query tabs with their own sessions, with every database connection carried by the connection's SSH session by default. Hosts and whole folders can now be marked sensitive, and a round of fixes covers exports, backups and the vault.

### Databases

- **A database on a connection.** A new **Database** tab in the connection and folder editors (inherited like the rest) names the engine, the address as seen from the host (empty: `127.0.0.1` and the engine's port), the database, a login credential, TLS and read-only. **Open database** sits next to Connect, in the connection's and the terminal tab's right-click menus, and **Double-click opens** gains a **Database** choice.
- **No port forward.** Through SSH (the default), every database connection is a channel on one SSH session to the host, so a server that only listens on its loopback works as is. Host-key and password prompts, jump chains and network profiles work as for a terminal.
- **In the tree.** Each database is a row under its connection, so the browser is at hand next to the terminal: the connection still opens a terminal, the row opens the Database tab. Rows can be named, taken out with **Show in tree** and folded away with the badge on the connection, like pinned bookmarks. One database is the default (right-click -> **Set as default**): listed first, and what **Double-click opens -> Database** opens. A database with a tab open shows green, like a connected connection. **Remove...** on a database row (or Delete) takes that one database off; the connection and its other databases stay, and when the default goes the next one shown becomes the default.
- **Several databases per host.** **Databases on this host** lists prod, stage or another server under one connection, each with only what differs - its own login, read-only, engine or address. Each is a row under the connection in the tree and opens its own tab. Folders keep the defaults, so servers sharing a DBA login set it once.
- **Logins on the spot.** With no login set, opening the database asks for one and saves it as a vault credential (or uses it once). **+ New login...** in the login lists of the Database and Kafka settings creates the credential without leaving the editor. The password field of both has the show / hide toggle.
- **Tree.** Databases with their size, tables and views grouped by schema with row estimates, a filter, system databases on request.
- **Query tabs.** An SQL editor with highlighting and table-name completion. **Ctrl+Enter** runs the statement under the cursor or the selection, **Ctrl+Shift+Enter** the whole script; **Stop** cancels on the server, and a row limit stops a large read on the server instead of reading it to the end (except inside your own PostgreSQL transaction, and for writes that return rows). Each tab has its own session, so `SET`, temporary tables and transactions carry across runs; PostgreSQL tabs show an open transaction with **Commit** / **Roll back** and ask before closing one.
- **Results.** A grid that stays fast with 100 000 rows, cell copy, a value viewer with JSON pretty-printed, CSV and JSON export, one chip per statement of a script. Values print as `psql` and `mysql` print them: exact numbers, `NULL` marked, binary as hex.
- **Tables.** Rows 200 at a time in key order, structure (columns, indexes, foreign keys) and DDL.
- **Guard rails.** Read-only connections refuse writes in the backend: only read statements are sent, inside a READ ONLY transaction that is rolled back. On a connection marked sensitive, statements that change data are listed for confirmation. Every write goes to the audit log.
- **A tab like the others.** Database tabs detach and redock, split into a terminal on the host, and come back with Reopen last session and workspaces with their SQL (nothing is re-run).
- **LLM access.** A Database tab can be shared over MCP or opened with `open_db` after you approve: listing and describing tables and running queries - always read-only, capped - and, with read-run, statements you approve (unless the share is auto-run).

### Sensitive connections

- **Mark a host or a whole folder sensitive.** **Sensitive** (General tab of the connection and folder editors) marks production or otherwise critical hosts: the LLM cannot list, open, change or route through them, the Database tab asks before statements that change data, and Kafka asks for the name before a delete. It is inherited like the other settings, so marking a customer or prod folder covers everything in it; **No** on a connection opts it out. The LLM can no longer change a folder that is sensitive or holds a sensitive connection. The flag existed before but had no control in the app.

### Fixes

- **Detached windows.** Closing a detached window with its X now ends a Kafka tab or local shell inside it too. The Kafka connection used to stay open and reconnect every few minutes, keeping its connection green in the tree and the Terminal count one too high.
- **Right-click menu.** Connections at the top level of the tree now offer Open VNC console and Open Kafka like the ones in folders.
- **Log.** The tray no longer writes a line for every menu rebuild.
- **New connection.** The hostname you type can carry the port and user: `db.example.com:2222`, `deploy@10.0.0.5:2200` or `[2001:db8::1]:2222` fill Hostname, Port and Username, at creation and when pasted into the Hostname field. A port in the hostname used to make the connection fail.
- **Kafka.** Ctrl+A in a record's Value, Key or Headers view selects that view only, instead of the whole window.
- **Export with credentials.** The login of a jump host (a bastion's credential, at any depth of the chain) now goes into the archive too; before, the bastion arrived on the other machine without a login. A dry-run import counts the port forwards of the connections it would create.
- **Backups.** Encrypted pre-restore snapshots are pruned to the Keep last N backups setting, like auto backups; every restore used to leave one behind for good. A restore staged by a very old version and applied after the upgrade works again instead of failing on every start.
- **Vault.** Locking the vault while a secret was being read or saved could leave that secret in memory, readable until the next lock or restart. A locked vault now holds no plaintext in that case either.

## [0.115.0] - Kafka on a connection

Kafka clusters open from the connection that reaches them: topics, a consumer, produce, topic admin and consumer groups in a tab, with every broker connection carried by the connection's SSH session.

### Kafka

- **Kafka on a connection.** A new **Kafka** tab in the connection and folder editors (inherited like the rest) turns a connection into a way into a cluster: bootstrap servers as seen from that host, through its SSH session (the default) or directly / from the jump host, read-only mode, TLS and SASL (PLAIN, SCRAM-SHA-256/512) with the login from a credential. **Open Kafka** sits next to Connect, in the connection's and the terminal tab's right-click menus, and **Double-click opens** gains a **Kafka** choice next to Terminal, Tunnel and VNC console.
- **No local tunnels.** Every broker connection is a channel on one SSH session to the host, and the broker names the cluster advertises are resolved there, so a cluster that only exists behind a bastion works without loopback forwards, hosts-file entries or sshuttle. Host-key and password prompts, jump chains and network profiles work as for a terminal, and a dropped session reconnects on the next request.
- **Topics.** List with partitions, message counts and under-replicated / offline flags; create, delete, truncate, add partitions, change the replication factor; partition details; config overrides edited as `key=value` lines; metrics (rate, throughput, size on disk) sampled every 15 s.
- **Consumer.** From the last N records per partition, the beginning, new records only, an offset or a time; one partition or all; a record limit and stop-at-end. It never joins a group and never commits. JSON values are pretty-printed, binary ones shown as a hex dump; filter as you type and export to NDJSON. **Keep only** (key, value or header contains) matches in the backend before storing, so a quiet needle in a busy topic fits the buffer, with "matched of read" counts and a limit that counts matches. Binary payloads match on the text inside them and on the base64 the list shows.
- **Topic tabs.** Each topic opens in its own tab inside the Kafka tab (Groups and Brokers are pinned) and keeps its consumer, filters and selected record until the tab is closed, also when the Kafka tab is split, moved, detached to another window or the window reloads. A topic can be open in several tabs (middle-click it in the list, or **+ Tab**), each with its own consumer, so one topic can be searched for two keys side by side. A dot and a count on the topic, its tab and the connection's tab at the top show what is being listened to, red when a consumer failed. Reopen last session and workspaces restore the tabs, not the consumers. The consumers of a cluster that hold records, running or finished, share one 256 MiB buffer budget.
- **Produce** records with key, value and headers as text or base64, null keys and tombstones, a chosen partition or the key-hash default.
- **Consumer groups** with state, members and lag per partition; offset reset (beginning, end, back N, offset, time) and delete for a stopped group. **Brokers** shows the advertised addresses and the controller.
- **Guard rails.** Read-only connections refuse writes in the backend, not just in the UI. Delete and truncate confirm; on a connection marked sensitive you type the topic name. Topic and group changes, produce and every open go to the audit log.
- **A tab like the others.** Kafka tabs detach and redock, come back with Reopen last session and workspaces, show up in the quick palette as `Kafka: connection / topic`, and a split next to one opens a terminal on the same host.
- **LLM access.** A Kafka tab can be shared with an LLM over MCP, or opened by it with `open_kafka` after you approve: listing and describing topics and groups, reading records (capped, never committing) and, with read-run, producing records you approve. Topic and group administration stays with you.
- **Import from kafka-tool.** **Settings -> Import -> kafka-tool** turns kafka-tool's `profiles.json` into connections with Kafka enabled, SSH passwords into the vault.
- **Used by.** A credential that holds a Kafka SASL login lists the connections and folders using it under **Used by** in Credentials, marked "Kafka SASL", so it no longer looks unused.

## [0.114.0] - Tray menu, smoother terminal, VPN in the connection path

The tray icon gets a full menu (and Quit works again on Windows with close-to-tray on), the terminal types and switches tabs more smoothly, and the connection editor shows which VPN the first hop goes through. Also: credentials show everywhere they are used, quitting with a VPN up is fast again, and the last session reopens with every tab.

### Tray

- **Right-click on the tray icon opens its menu on Windows again, so the app can be quit with close-to-tray on.** The menu never opened there, which left no way to quit a window closed to the tray short of turning the setting off. Fixed by moving to Wails v3 beta.31.
- **The tray menu does more.** VPN profiles and tunnels, each ticked while it runs, start or stop with a click without opening the window (a failure comes back as a notification); Favorites and Recent connect like a double-click in the tree; Lock vault locks it. Quit asks first when sessions are open, as closing the window does, instead of dropping them.

### Terminal

- **Typing feels immediate.** Output reached the terminal one frame late on top of its own render frame; a keystroke echo is now written as it arrives. Bursts are still batched, so fast output paints as quickly as before.
- **No blink when switching tabs.** A tab's renderer is kept for 15 seconds in the background instead of being rebuilt from blank on every switch, and a split tab repaints before it shows.
- **Back in a split tab, focus returns to the pane you were in**, not the first one.
- **Linux: no stale line under the cursor, and Ctrl+Tab no longer needs a second press** before typing reaches the terminal (GTK used the key for its own focus moves).
- **Splitting a local shell opens another local shell** instead of failing with "not found".
- **Ctrl+Shift+V pastes once on Linux.** WebKitGTK has its own paste on that key, and since v0.113.1 fixed the clipboard read, both pasted. Thanks to @ivanpavlina for finding and fixing this and every terminal entry above.

### Network profiles

- **Clearer actions on a profile.** Test is now Connect, and turns into Disconnect while the tunnel runs; Pause shows its state and turns yellow while paused, and Resume connects the tunnel again instead of leaving it down until the next connection; Browser sits behind a divider. Each button has an icon.

### Connection editor

- **The path on the Connection tab shows the VPN.** When the first hop dials through a network profile, the profile appears between this computer and the first jump host, drawn with a dashed border in the VPN colour because it carries the connection rather than being an SSH hop. It shows the profile kind, whether it is up, down or paused, "auto" when it is used only if the host is not reachable directly, and where it comes from: a folder, or the bastion that supplies the first hop when the connection sets no network itself (the bastion's profile is what the first hop uses then). A click jumps to the Network setting below. A profile that no longer exists is marked in red.

### Credentials

- **"Used by" lists every place a credential is used.** The list showed only folders and connections. It now also shows inventory folders that use the credential for their API token or VNC login, network profiles that use it for a password, client certificate, setup key or auth key, Infisical servers and the sync target. A click opens the folder in the tree, the network profile on its Settings tab, or the matching Settings section. Opening Settings through a link like this no longer lands on the section you had open last. Deleting a credential that one of these still uses is now refused, as it already was for connections, so a VPN profile or inventory folder can no longer end up pointing at a credential that no longer exists.
- **Drag and drop in the credentials tree works like the connections tree.** Dropping onto a credential inside a folder moved it to the top level, and hovering a folder lit up the whole tree as the target. Every row is now a drop target: the middle of a folder row drops into that folder, its top or bottom edge next to it, and a credential row into that credential's folder. Only the empty area below the rows moves to the top level. The folder that receives the drop is highlighted, a drop that would do nothing shows the no-drop cursor, and several selected folders can be dragged together, with a count on the drag image as in the connections tree.

### Tabs

- **Reopening the last session brings back every tab.** The saved tab set was rewritten only when the list of tabs was replaced, not when a tab was added to it, so a connection opened shortly before quitting (one that took a moment to connect, through a VPN and a bastion, say) was often missing from the "Reopen last session?" prompt on the next start. The set is now saved whenever anything in it changes.

### Quit

- **Quitting with a VPN profile up no longer takes several seconds.** With profile sync on, quitting told the other machines that this one no longer uses its VPN profiles, a round trip to the sync storage that the quit waited for in full (over 10 seconds on a slow server). It now waits at most two seconds; past that, the other machines see the profiles free once the record goes stale, as they would after a crash.

### Dynamic inventory

- **The error mark on an inventory folder clears soon after the API is reachable again.** A failed refresh (a Proxmox cluster behind a VPN you had not connected yet) waited the folder's full refresh interval before the next try, so the red `!` stayed for minutes after connecting. A failed refresh is now retried after 15 seconds, then 30, 60 and so on up to the folder's interval.

### Android

- **VPN profiles that need a plugin behave predictably on a phone.** NetBird, Tailscale, OpenConnect, OpenVPN and Check Point run as a plugin process, which Android cannot start, so a profile of that kind synced from a desktop never brings its tunnel up there. On auto such a profile now dials directly at once, without the three-second probe, which works when the official VPN app is connected as the system VPN. On always it refuses with a message saying so, instead of "plugin is not installed - download it", which a phone cannot do. The profile list and the connection path mark these profiles "not on mobile" or "direct on mobile". WireGuard profiles are built in and work on Android as before.

## [0.113.1] - Go security rebuild, terminal middle-click paste

A security rebuild on the current Go release, with middle-click paste in the terminal fixed on Linux and closing tabs with a middle click no longer pasting into the terminal that stays open.

### Security

- **Built with Go 1.26.9.** v0.113.0 and earlier were built with Go 1.26.3, and the app reached `crypto/tls`, `net/http` and `golang.org/x/net` issues fixed since. This release also takes the current `x/net` and `x/crypto`. The VPN plugins are rebuilt the same way (NetBird 1.3, Tailscale 1.3 with Tailscale 1.104.1, OpenConnect 1.2, OpenVPN 1.1, Check Point 1.1); the plugin cards offer the update.

### Terminal

- **Middle-click closing tabs could paste into a terminal.** On Linux, closing a row of tabs with the middle button now and then pasted the primary selection into the terminal that took focus between clicks, and ran it if it ended in a newline. It showed up with remote sessions, whose slower disconnect let focus return mid-click. A middle click on tabs, buttons and the rest of the window no longer pastes; in a terminal or a text field it pastes as before.
- **Middle-click and right-click paste in the terminal read the right clipboard.** On Linux the terminal's own clipboard read never finished, so a middle click only pasted through the system's primary selection: another app's selection rather than what you last selected or copied in the terminal, and with a newer WebKitGTK it would have pasted twice. The terminal now reads the clipboard through the app and owns middle-click, so it pastes once, the text you selected (selecting copies in the Linux copy/paste mode). Thanks to @ivanpavlina for tracking it down (#6).
- **The 30-second clear of a copied password** uses the same clipboard read, which on Linux could hang the same way; it now reads through the app too.

## [0.113.0] - Tunnels, Check Point, and a new connection editor

Connections that exist only for their port forwards can now run as tunnels: no shell and no tab, started with the app if you like, kept up through drops, and managed from one panel in the status bar. Check Point remote access VPNs join the network profiles as a new plugin, and the connection editor is regrouped into tabs.

This is the first release with contributions from outside the project: @ivanpavlina wrote the tunnel manager, the Check Point support and the RSA host key fix (#2, #3, #4). Welcome, and thank you.

### Connection editor

- **Settings in tabs.** The connection editor is split into General, Connection, Terminal, Forwards, VNC and Advanced, and a folder's editor has the same tabs with the same settings in the same places. It reopens on the tab you used last.
- **A header that says what is going on.** Next to the name: `user@host:port`, the folder path, and the connection's state (connected, or for a tunnel how many of its forwards listen). Save, Connect (or Start / Stop tunnel and Terminal) and VNC stay in the header; the different-credential panel and Delete moved to its **...** menu.
- **Double-click opens** replaces the separate Tunnel only and "Open VNC on connect" settings: one choice of Terminal, Tunnel or VNC console, so the two can no longer both be on with one silently winning. Existing settings carry over; a connection that had both on opens as a tunnel, as before.
- **The jump chain is drawn** as it is dialled, from this computer through each hop (with its connection's icon) to the host, with where the chain comes from under it. **Edit chain** opens the editor.
- **Inherit options name what you get**, for example "(inherit: on, from CLOUD)" in a folder-inherited select.

### Tunnels

- **Tunnel-only connections.** **Double-click opens: Tunnel** on a connection or a folder (inherited like the others) makes the connection a tunnel, the `ssh -N` case: it connects without a shell or a terminal and holds just its port forwards. Double-click or Enter starts the tunnel instead of opening a tab, and never stops one that is already up. Right-click offers Start / Stop tunnel, Show in Tunnels panel and **Open terminal** for when you do want a shell there, and the connection editor's header offers **Start tunnel** / **Stop tunnel** with **Terminal** next to it. Accounts without a login shell work, since no shell is asked for.
- **Start tunnels with the app.** **Start with the app** (in the Forwards & tunnel tab) brings the tunnel up once the vault gate is passed. A launch start keeps retrying while the network or the server is not there yet, so starting the app before Wi-Fi or a VPN is fine. After "Skip" at the vault gate, tunnels that need a vault credential wait in error and start on their own after the next unlock.
- **A tunnel starts all its forwards.** A tunnel connection exists for its forwards, so starting it brings up every saved forward, whatever its auto-start flag says. A forward you stop in the running tunnel stays stopped across a reconnect, and the next start brings it back. A start by hand ends in a notification with the result ("Tunnel X up, 3/3 forwards listening", or why it failed); a launch start or a reconnect only speaks up when it fails or comes up with a forward down.
- **Tunnels panel.** A **Tunnels n/m** segment in the status bar (green, yellow while one reconnects or a connected tunnel has a forward that should listen and does not, red when one failed) opens a panel with every tunnel grouped by folder: state and uptime, the reconnect countdown, the last error, Start / Stop per tunnel and for all of them, a filter, and per tunnel its forwards with their state, traffic and a Start / Stop of their own. A failed tunnel offers **Try again** and **Clear error**. Tunnel connections also get a small cable icon in the tree, coloured by state. While there are tunnel connections this segment also carries the count of listening port forwards (tooltip and panel header) instead of a second cable icon next to it.
- **Tunnels come back after a drop.** A tunnel that was up and lost its connection reconnects until it succeeds or you stop it, waiting 1, 2, 4 ... up to 60 seconds between tries, and brings every forward up again except the ones you stopped, so one that failed before gets another try. Only network failures are retried: a rejected host key or a failed login stops the tunnel in error instead of asking again every minute. A start by hand tries once and reports.
- **Port forwards in the editor follow the tunnel.** For a tunnel connection the Forwards & tunnel tab shows the tunnel's forwards with their live state, starts and stops them in the tunnel, and offers **Start tunnel** while it is down instead of opening a terminal tab.
- **Deleting a connection stops its tunnel**, whether it was deleted here, by an MCP plan or by a sync pull, so no hidden session keeps its ports.

### Port forwards

- **A forward no longer starts twice.** With two sessions on one connection (two terminals, or a terminal next to its tunnel), the second one started the auto-start forwards again: fixed ports failed with "port in use", and an auto-port or remote forward really started twice and left the first listener running with nothing to stop it. A forward that already runs in another session is now left alone, and the Port forwards section shows each forward's state whichever session holds it.
- **The quit prompt counts tunnels separately**, so one open tab next to three tunnels no longer reads as "4 active SSH sessions" without explanation.

### Network profiles

- **Check Point VPN profiles.** A new **Check Point** profile type reaches hosts behind a Check Point remote access gateway (the one Endpoint Security VPN or `snx` would connect to) through the new optional Check Point plugin, in userspace like the other VPNs: no client install, no TUN adapter, no admin rights, next to other tunnels. The profile takes the gateway, a username, the password (typed, or a stored vault / Bitwarden / KeePass credential, or asked at login) and where a one-time code comes from when the gateway asks for one. The gateway's own-CA certificate is pinned on the first connect, a refused login is asked again in full (and the connect stops after three refusals, so a wrong stored password cannot lock the account), and **Details** shows the address, DNS and the networks the gateway routes, which the app proxy also follows. Certificate and browser (SAML) logins and the IPsec transport are not supported yet. Coming from `snx-rs`: its config keeps the password base64 encoded, decode it first.
- **The Check Point plugin** is installed under Settings > Network profiles > General > Plugins like the others, once its first release (`checkpoint-v1`) is published in ssh-tool-plugins.

### SSH

- **Reconnecting to a host with a trusted RSA host key works again.** The connect offered only the legacy SHA-1 `ssh-rsa` signature for a pinned RSA key, which OpenSSH 8.8 and newer refuse, so every reconnect to such a host failed with "no common algorithm for host key". It now offers `rsa-sha2-512` and `rsa-sha2-256` first; the pinned key is still checked as before. Thanks to @ivanpavlina for the report and the fix (#1, #2).

---

## [0.112.1] - Signed Fedora packages

The Fedora repository installs again with `gpgcheck=1`: its packages are now signed, not only the metadata.

### Packages

- **The Fedora repository installs again with the instructions as given.** The dnf repository signed its metadata but not the packages, so `dnf install ssh-tool` with `gpgcheck=1` failed with "The package is not signed". Every package in the repository is now signed with the repository key, older versions included. If you switched to `gpgcheck=0` as a workaround, you can turn it back on.
- **The README describes the apt and dnf repository** at repo.sshtool.app; it still said the .deb and .rpm were not attached to releases.

---

## [0.112.0] - OpenVPN, and your VPNs for a CI runner

OpenVPN joins the VPN profiles, AnyConnect sessions now resume without a new login, and one proxy lets a CI runner, a script or a browser reach your customers through the VPNs. The Network profiles page is reorganised into a list with a tab per profile.

### Network profiles

- **A reorganised Network profiles page.** A list on the left (General, your profiles with a dot for a tunnel that is up, New profile) and the selected item on the right. A profile opens on Overview (mode, idle stop, how many connections and web bookmarks use it, when the session ends), Settings, Proxy and Details tabs, with Test, Pause, Browser and Stop above them. General holds the plugins, the defaults for every profile and the app proxy.
- **OpenVPN profiles.** Import a server's .ovpn and connect through the new OpenVPN plugin, in userspace like the other kinds: no TAP / TUN driver, no admin rights, several servers at once. UDP or TCP, tls-auth and tls-crypt, AES-GCM, ChaCha20-Poly1305 and AES-CBC, key renegotiation, reconnects, username and password with a static or dynamic challenge or Access Server's one-time code question answered from a TOTP in Bitwarden or KeePass, browser (SSO) logins and phone approvals, auth-token for the rest of the session, servers with LZO / LZ4 compression (unpacked on arrival; nothing is compressed on the way out). The client certificate and key from the file become a certificate credential (expiry tracked), the tls-auth / tls-crypt key goes to the vault. Not yet: tls-crypt-v2, TAP.
- **A browser through a VPN profile, and web bookmarks in the tree.** **Browser** on a profile opens an isolated browser (its own kept profile per VPN) in which the customer's networks, its connections' host names and intranet names go through the tunnel and the rest of the web directly. **New web bookmark** adds a bookmark to the tree; it inherits the folder's network profile like an SSH connection, so a bookmark under a customer's folder opens in that customer's VPN browser.
- **App proxy: your VPNs for a CI runner, a script or a tool.** One SOCKS5 proxy (username and password, General -> App proxy) for every profile marked Reachable through the app proxy; each address goes through the VPN whose networks contain it, anything else is refused, and the tunnel comes up on demand with its login. **Copy gateway command** builds a tun2socks gateway container that sends only those networks into the proxy, so a GitLab runner in Docker reaches your customers with `network_mode = "container:sshtool-gw"` in its config, without any change to `.gitlab-ci.yml`; its other traffic stays local. A profile's networks come from what the server pushed (full-tunnel default routes left out), the connections that use it and networks added by hand. Overlapping networks go to the most specific route, then the VPN that is up, or to the profile you pick. A profile can also have a separate proxy of its own, for a runner that must stay apart.
- **OpenConnect: password change at login.** When the gateway asks for a new password (expired, or offered by Cisco ASA before it expires), the form is recognised and asked as "new password" / "confirm new password" - nothing stored is filled into it, and the two must match before anything is sent. Leaving both blank skips an optional change. Once the tunnel is up, the new password replaces the old one in the vault credential it came from (the old one stays in the credential history); a typed or Bitwarden / KeePass password is only noted in the log. Before this, the change form was taken for a second login and could receive the second password or a one-time code.
- **OpenConnect: AnyConnect sessions survive the idle stop.** The idle stop no longer logs out of the gateway: the session stays open there, and the next connect resumes it without a login or one-time code while the gateway still holds it (otherwise the normal login follows). The session cookie is kept in memory only. **Log out of the gateway** under Idle stop on the profile turns it off. Needs the OpenConnect plugin openconnect-v1.1 (the plugin offers the update).
- **OpenConnect Details show when the session ends.** The session end time (with the time left) and the gateway's idle timeout, when the gateway announces them. The plugin also logs when the tunnel drops and comes back, and the engine's own warnings.
- **The Plugins card loads at once.** It asked GitHub for the newest release once per plugin and probed each installed plugin in turn, which took seconds; now it is one request, remembered for 10 minutes, and the probes run side by side.
- **Test on one network profile no longer greys out the others.** The button shows "Testing..." on its own profile only. The log gives how long a connect took, and the OpenConnect plugin splits it into the gateway's first answer, the login and the tunnel setup after it.
- **A hostname with a stray space or line break connects.** A pasted hostname ending in a newline reached the dialer as is ("no such host"); it is trimmed on save and on every connect, so existing entries work too.
- **OpenConnect: DTLS from the start.** A gateway packet arriving during the DTLS MTU probe failed it ("buffer is too small"), so the tunnel started over TLS only and switched to DTLS a minute later.
- **Synced tunnel presence: no more "HTTP 423".** This machine's presence updates (a tunnel coming up, going down, the periodic check) no longer run at the same time, and a file the WebDAV server holds locked (Nextcloud) is retried instead of logged.
- **Deleting a network profile no longer breaks what used it.** Connections, folders and inventory folders set to the deleted profile fall back to their inherited network, and Bitwarden / Infisical servers go direct; before, every connect failed with "network profile ... not found". References left by earlier deletes are cleared when the app starts.

---

## [0.111.0] - Corporate VPNs without the vendor client

Corporate VPNs without the vendor client: Cisco AnyConnect, Fortinet, F5, GlobalProtect and Pulse as network profiles, with client certificates kept in the vault and one-time codes from Bitwarden or KeePass filled in at login. Also new: a Health check report for Gather facts, a release-candidate update channel, and a round of security hardening across MCP, links and remote commands.

### VPN profiles

- New **OpenConnect** network profiles for SSL VPN gateways: Cisco AnyConnect and ocserv, Fortinet, F5 BIG-IP, Palo Alto GlobalProtect, Pulse / Ivanti and Juniper Network Connect, through the optional OpenConnect plugin. Userspace like the others - no adapter, no admin rights - so two gateways can be up at once, even with overlapping address ranges.
- Logins with a username, a password (typed on the profile, stored, from Bitwarden / KeePass, or asked) and a second password for gateways with a second login or a one-time code: asked (MobilePASS and other tokens), a stored password, or an item's TOTP. Prompts say which login each field belongs to (`[1st login - password]`); a rejected login is asked again in full instead of resending stored answers into a lockout. Each login round is logged without its values.
- Client certificate login, from a certificate credential or imported on the profile form from a file or pasted PEM.
- Self-signed or private-CA gateway certificates: the first connect asks once and **Trust & remember** pins it on the profile.
- **Details** on a running profile: address, gateway, transport, MTU, routes, DNS and banner, with Copy. MTU override and TLS-only option.
- A synced OpenConnect profile already up on another machine gets the take-over prompt WireGuard has: most gateways allow one session per user.

### Network profiles

- **Stop an idle tunnel**: how long a tunnel stays up after its last SSH session closes is now a setting (right away, minutes, hours or never; default 2 minutes), with a per-profile override on each card.
- Connection and folder pickers name the real profile type (AnyConnect, NetBird, Tailscale, WireGuard); everything that was not NetBird used to say WireGuard.
- Profile cards fit on one row; the profile form is two columns.
- Drop-down lists across the app match the text fields of the current theme instead of the plain system control.
- A disabled *Add profile* button looks disabled and says what is missing, instead of doing nothing on click.

### Credentials

- New **client certificate** credential: import a `.pfx` / `.p12` (including the AES-encrypted ones current OpenSSL and Windows export), a PEM with certificate and key, or a certificate + key pair. Kept in the vault, so it syncs and backs up; the file password is only used to open it. The certificate's expiry drives the usual expiry warning, and *Replace certificate* takes a renewed one.
- A credential's expiry can be set as **in N days** (or 30 / 90 / 365 with one click) next to the date, and a picked date shows how many days away it is.
- Credential folders can wear an uploaded icon like connections, folders and credentials; before, they only had the built-in icons. Exports carry it.
- **One-time codes**: a Bitwarden / Vaultwarden item or KeePass entry with a TOTP shows the current code with *Copy code*, and **One-time code from** on a folder or connection answers an SSH server's verification-code question from it, next to the stored password or key - for example a key from the vault plus a code from Vaultwarden. Each answer is sent once per connect, and only what is left is asked. *One-time code from* has its own From Bitwarden / From KeePass pickers.

### Updates

- Settings -> Updates has a *Channel*: *Release candidates* is an opt-in for the test builds of the next release (`vX.Y.Z-rcN`). They install through the same updater, the update dialog shows the changelog of the release they lead to, and the release itself replaces the candidate when it ships. *Stable* stays the default and never sees a candidate.
- A release candidate is no longer treated as a development build, so updating from one does not warn that a dev build will be replaced.

### Plugins

- The VPN plugins (NetBird, Tailscale and the new OpenConnect) now live in their own repository, [ssh-tool-plugins](https://github.com/fpenezic/ssh-tool-plugins), each released on its own (`netbird-v1.2`, `tailscale-v1.2`, `openconnect-v1`). Installed NetBird / Tailscale helpers are offered the update once; older app versions keep downloading from the previous releases.
- The NetBird and Tailscale helpers are rebuilt on current dependencies (NetBird 0.80, golang.org/x/crypto, x/net, gRPC, quic-go and others), closing the advisories reported against the old ones. They ship as `helper-v1.1`; the app now understands patched helper releases and offers the update under Settings -> Network profiles -> Plugins.
- A plugin download shows its progress (finding the release, downloading with MB done, verifying, installing) instead of a button that just stays greyed out.
- The app update's progress bar no longer flashes a moving bar that snaps back to 0% when the download starts.
- Plugin cards and About show the helper release and the NetBird / Tailscale version inside it (e.g. helper-v1.1, NetBird 0.80.0), and About updates when a plugin is installed or removed - it used to say "not installed" until Settings was reopened.
- An installed plugin with a newer helper release gets a toast and a status bar pill; a click opens the Plugins cards. The update hint says which helper release is available instead of comparing with the app version.

### Tabs

- Drag a workspace by its name in the tab bar to move all its tabs together. A tab dropped on the left edge of a workspace's name goes in front of the workspace without joining it, so a tab can now sit first when a workspace starts the bar.
- The status bar shows running log tails the way it shows captures: a segment with the line count while any tail is open, minimised or in its own window. A click opens the tail (or brings its window forward); with several, it lists them to pick from.

### Fleet

- Gather facts reads docker / podman containers (state, health, exit code, engine restarts, compose project), and the Health check preset and report include them: unhealthy, restarting or failed containers need action, ones that crashed and came back recently need attention, and containers stopped on purpose can be marked expected. Read as the login user, so it needs the docker group; without it the report says "no access" rather than "no containers".
- MCP: an LLM can gather facts from a folder or a list of hosts (`list_facts`, `gather_facts`) and read stored runs (`facts_history`, `facts_snapshot`) to write a status or health report. One approval lists every host - untick any to leave it out - every fact and the exact script; nothing connects before it. Folder runs land in the folder's report history, and the LLM gets the folder's thresholds and expected failed units with the results.

- Gather facts has a *Report* view: a health report with a status per host, only the findings that need someone, optionally the changes since a run you pick, and disk trends (growth per 30 days, the date a filesystem would fill at that pace), the full table as an appendix. *Save report…* writes one HTML file to print or save as PDF. The last 24 runs per folder are kept for the comparisons. *Report settings…* (per folder) sets the warning and critical disk levels, how old the last update must be before pending security updates flag a host, how long a reboot may wait (counted from when the new kernel was installed), and failed units that are expected and only listed (units already ignored in Server status, for the host or a folder above it, count as expected too). A *Prepared by* name and the time the file was generated sign every report, with an optional company logo.
- Gather facts: *Save as preset…* keeps a set of facts (with the custom column and timeout) under a name, and a folder opens on the facts its last run used.
- Gather facts has a *Health check* preset for the recurring report a customer contract asks for: patch level, capacity and availability. New facts: disk and inode use per filesystem (in the mount's cell; separate columns in exports), *Last update* (the last upgrade, from apt or dnf history), *Newer kernel* (installed but not running) and *Boots 30d*. Cells turn yellow or red past 80% / 90% use, a kernel waiting for a reboot, or 30 days without an update, and chips on top count those hosts.
- Gather facts: failed systemd units are listed by name (*Failed units*), not only counted. Updates and security updates are separate columns, and security counts packages rather than advisory lines (one package can carry several advisories). Network shares (CIFS, NFS, sshfs) are marked "(net)" and left out of *Disk total* and *Find similar*. Exports give uptime in days as a number.
- Fleet tools (and Run command on many hosts) no longer fail with "handshake failed: i/o timeout" on servers that are slow to accept a key, e.g. when their opkssh AuthorizedKeysCommand waits on a slow DNS resolver. The connect timeout now covers reaching the server; once it answers, authentication gets up to 90 seconds.
- Fleet tools on a folder leave out inventory VMs the provider reports stopped; picking hosts by hand still includes them.
- Gather facts on a folder asks the hosts the folder has when you press Run, not when the dialog opened: after pinning an inventory host, *Run again* no longer counted it twice (as the new connection and as an "unknown dynamic entry").
- Gather facts: a host that runs out of time is listed under "Did not answer" with the fact it was still collecting, instead of showing as answered with the rest of its facts empty.

### Security

- Values the app passes to remote commands (capture interface and filter, log tail unit / path / container, route lookup) are quoted unless they are plain words. Before, a value containing `;`, `|` or `&` reached the remote shell unquoted.
- Links with a `vbscript:` URL are refused like `data:` and `blob:`.
- MCP: the read-only check that lets an LLM's command run without asking now reads the whole command. Before, a second line (`ls` then a newline and anything), `env CMD`, `find -delete` / `-exec`, `sed -i`, awk's `system()` and setting forms such as `git config KEY VALUE`, `date -s` or `ip link set` passed as reads and ran without an approval. A `VAR=value` prefix other than the locale ones now asks too. `awk`, `sed`, `less` and `more` left the built-in list; add them to the allowlist in Settings to auto-run them again. The yolo check sees past a newline as well.
- MCP: an LLM opening a connection can ask for read or read-run access, never auto-run (yolo); the approval shows which access it asked for.
- MCP: committing a plan writes exactly what the approval showed. Items an LLM staged while the approval was open used to be written with it; they now wait for their own commit.
- MCP: a connection marked sensitive is off limits in every tool, not only connect. The LLM can no longer edit it, add a forward to it, use it as a jump host, or open a connection whose jump chain goes through it, and its name no longer shows in icon and jump hints.
- MCP: an approval answer only counts for the kind of request it was shown for.
- Opening the app a second time hands its arguments to the running one only with a token from the data folder. Before, any local program, including another user's on a shared machine, could make the app open a local shell in a chosen folder or fetch an import link.
- Updates without a published sha256 are refused instead of installed unverified.
- Links opened from the app go to the browser only when they are http, https or mailto; file: and custom protocol links are refused.
- *Open in external terminal* and *Open in system terminal* refuse a host or user name that starts with `-` or holds shell characters; such a name could make ssh or the shell run a command on this machine.
- The SSH exclusion in a packet capture is used only when the address the server reports is a real IP address and port.
- An unused session-share link expires after 30 minutes even when no other share is started.
- The app log file is readable by its owner only.
- Revealing a credential's secret, or copying a connection's password, is written to the audit log.

## [0.110.0] - Upload to and download from many hosts

Send a file to many hosts, or collect files such as logs from all of them
into a folder per host - from the Fleet bar or from selected terminal
tabs. Plus two fixes.

### Fleet

- **Download files** from many hosts: a file, a folder or a pattern like
  `/var/log/nginx/*.log`, into one local folder with a subfolder per
  host. Sizes are checked first and a download over 500 MB asks once
  more; "Skip size check" starts at once.
- **Upload file** to many hosts: a file or a folder into a remote
  directory, with skip / replace-if-changed / always-replace for files
  already there and optional permissions.
- Both can be minimised to the status bar while they run.

### Terminal

- With several tabs selected, the tab menu offers Upload, Download and
  Reconnect for all of them. Upload and download go over the open
  sessions, so hosts behind a password prompt or 2FA work too.

### Fixes

- Emptying a local forward's port and saving now switches it to an
  automatic port; the old fixed port used to stay.
- The settings button in a pane header now finds inventory hosts in the
  tree.

---

## [0.109.0] - Bookmarks in the tree, credential search, password fix

Forward bookmarks can sit right under their connection in the tree,
credentials get a search box, and a connection's own password now works
inside a folder that has a password credential.

### Connection tree

- Forward bookmarks can be shown in the connection tree, as rows under
  their connection. Turn it on per bookmark with the bookmark button on
  its chip in Port forwards, or "In tree" when adding one. Double-click
  or Enter opens it, connecting and starting the tunnel first when
  needed. A badge on the connection shows how many there are and folds
  them away.

### Credentials

- Search box above the credentials tree: matches name, default user,
  hint, tags, kind, backend and folder names. Every word must match,
  folders with hits open, Enter selects the first hit, Escape clears.
- Credential rows are one line, like connection rows: the kind sits on
  the right and the hint moved to the row tooltip.
- A connection's credential can be set to **None**: the folder's
  credential is no longer inherited, so the connection's own password is
  used, or the username and password are asked at connect.
- The connection editor says when the connection's own password
  overrides the credential's password.

### Fixes

- macOS builds failed since 0.107.0: a frontend import resolved to the
  wrong file on a case-insensitive filesystem. A test now catches this on
  any platform.
- A connection with its own password inside a folder whose credential is
  a password failed with "unable to authenticate": only the first
  password was ever sent. The connection's password is now tried first,
  then the credential's. The same bug stopped the password prompt from
  appearing after a wrong saved password.

---

## [0.108.0] - Bastions as connections, port conflicts, connection settings

A jump host can now be any saved connection or inventory host, defined
once. Plus clearer tunnel port conflicts and more connection settings.

### Jump hosts

- A jump hop can now be a saved connection or a host from any inventory
  folder (Proxmox, Hetzner, DigitalOcean, Linode, Vultr, Scaleway, AWS
  EC2, Ansible) instead of a typed-in host. Pick "Saved connection" on the
  hop: the bastion's address, user, credential and its own jump chain are
  read from it at connect, so changing the bastion once changes every chain
  through it. An inventory host follows its address from the last refresh.
- A bastion inside the folder it is the jump host for connects directly,
  and its neighbours go through it.
- Connect errors name the bastion by its connection name.
- Deleting a connection that other chains jump through warns first.
- Bastions are marked in the tree with how many use them, a folder that
  sets a jump chain carries a route mark, and the connection detail lists
  who jumps through it, each entry one click from the tree. Settings ->
  Connection tree chooses Off, Bastions only (default) or Bastions and
  routed connections.
- The tag filter gets a Role group: role:bastion (inventory hosts
  included) and role:behind-bastion. The Via filter names a saved-
  connection bastion.
- The connect order shown in the editor tooltip and the "inherited" hint
  was reversed for chains of two or more hops.
- A host that does not answer behind a bastion, or accepts the connection
  but never completes the SSH handshake, now fails after the connect
  timeout instead of staying on "connecting".

### Tunnels

- A local port that is taken says who holds it: another tunnel (by name
  and connection), another program, or a Windows reserved port range.
  "Start on a free port" runs the tunnel once on a free port, keeping the
  saved one.
- The tunnel editor warns while you type a port that is in use or set on
  another saved tunnel.
- Tunnels that start on their own (auto-start, after a reconnect) report a
  failed start, and an auto-port tunnel says when it could not get its
  previous port back.
- The tunnel popover and the quick palette showed some errors as raw JSON.

### MCP

- The provisioning tools take jump_connection: a saved connection, an
  inventory host or one created earlier in the same plan as the bastion,
  on create_connection, set_folder_settings and now edit_connection too.
  An inline jump host that matches a saved connection gets a hint to
  reference it instead.

### Settings

- Settings -> Connection adds auto-reconnect attempts and the longest wait
  between them, Connect all parallelism, pause and confirm threshold, and
  how long a shared bastion connection stays open after its last session.
- Tree-row options (colour tag as background, active row emphasis) moved
  from Appearance to the new Connection tree section.
- Resolved & inherited sits at the bottom of the connection detail and
  starts collapsed.

### Under the hood

- Wails v3.0.0-beta.28 (from beta.18): among others, the window recovers
  when the WebView2 process fails instead of staying blank, and a right
  click on the Linux tray icon no longer also runs the click action.
- opkssh 0.16 / openpubkey 0.25. opkssh 0.16 changes how GQ signatures
  are verified: with GitHub as the provider and GQ signing, a client and
  a server on different sides of 0.16 do not accept each other's
  signatures. Other providers are not affected.
- The opkssh login opens the browser through the same launcher as every
  other link, with no console window.
- Go 1.26, newer x/crypto, x/net, SQLite driver, SFTP and MCP SDK.

### Fleet tools

- Running a fleet tool on a folder includes hosts of inventory subfolders
  that were never expanded.
- Saved connections and inventory hosts selected together (Ctrl+click) can
  go into Compare file and the other fleet tools as one set.
- The TLS certificate check reaches a host the way a connect does: through
  its jump chain or network profile, so bastion-only hosts no longer fail.

---

## [0.107.0] - Workspace frames, quick connect, richer About

Workspace tweaks, quick connect for one-off hosts, and an About page
with more detail on the components inside the build.

### Workspaces

- Opening a workspace no longer closes the tabs you were working in. Its
  tabs open next to them, grouped in a coloured frame with the workspace
  name in front. Click the name to save the frame back into the workspace
  or close just those tabs. Opening a workspace that is already open
  focuses it instead of connecting everything twice, and several
  workspaces can be open side by side.
- "Save changes" writes only the workspace's own tabs, so tabs opened for
  something else stay out of it.
- Drag a tab into a frame to add it to the workspace, or out of it to
  remove it; the tab's right-click menu has the same as Add to / Remove
  from workspace. A dot on the frame's name marks changes not saved yet.
- New workspace from selected tabs: Ctrl/Shift+click the tabs you want,
  right-click, and only those become the workspace - no need to close the
  ones that do not belong.
- Frame names can be shown as just an icon (Compact labels in the name's
  menu).

### Settings

- About shows what the build is made of and runs on: commit date, OS,
  the rendering engine (WebView2 or WebKitGTK version), Go, installed
  plugins with their versions, and the data and log folders with an Open
  button. A collapsible Components list names the bundled versions of
  Wails, opkssh, WireGuard, the SSH library, SQLite, xterm.js, Svelte and
  more, all read from the binary itself. "Copy diagnostics" puts the lot on
  the clipboard as text for a bug report - no hosts or profile data.

### Fleet

- Compare file across more than two hosts shows each variant as a coloured
  group with its hosts, the most common one first, so it is clear which
  servers differ. "Diff vs variant 1" diffs an odd one out against the
  majority; clicking a host puts it on the right (Shift+click: left), and
  the diff headers carry the variant colour.

### Connections

- Quick connect: SSH to a typed-in `user@host[:port]` without saving a
  connection, from the tab bar's + menu or by typing the address into
  Ctrl+K. It can borrow a folder's jump host, credential and network
  profile, so a one-off box behind a bastion is one step. Quick tabs
  reconnect and split like any other, stay out of restore and workspaces,
  and "Save as connection" on the tab keeps one after all. Recent targets
  are suggested, on this machine only.
- Adding a tag suggests the tags already in use, most used first, as you
  type (or as soon as the field gets focus). Arrow keys and Enter pick
  one, so the same tag is not spelled three ways across the tree.

### Fixes

- Dynamic inventory hosts have a right-click menu again: connect (or
  connect all selected), the fleet tools - gather facts, TLS check, compare
  a file across the selected hosts, copy SSH key - and copy address.

- Dynamic folders whose API token lives in the vault no longer report
  "token secret not in vault" right after start. The background refresh now
  waits while the vault is locked and runs for every such folder the moment
  it is unlocked (by passphrase or auto-unlock). A manual "Refresh now" on a
  locked vault still says so.
- Closing the focused tab no longer moves focus onto a hidden tab. Focus
  goes to the last visible tab, and Ctrl+Tab and Ctrl+1..9 skip hidden tabs
  as well.
- Clicking the update notification or the tray icon no longer takes a
  maximised window down to its normal size on Windows.

## [0.106.0] - Ignore failed units by folder, local shell tabs, sortable facts

### System status

- **Failed units you know about can be ignored, on one host or a whole
  folder.** In System status -> Services, a failed unit offers *Ignore
  on* this host or any folder above it; a folder covers every host below
  it, dynamic inventory hosts included, so one quirk shared by a cloud
  project's image is a single click. Ignored units stay listed (greyed,
  with where they are ignored) but no longer light the status bar's
  "N failed" warning, so a new failure still stands out.
- **WSL and Linux local shells get the Processes and Services tabs.**
  The failed-units chip on a local shell now opens the same System
  status tabs as on a connection, read-only: units and their journal,
  the top processes, and *Ignore on this machine* (per WSL distro). No
  kill, restart or log tail there - that shell is one click away.
- **The failed-units warning can be switched off** altogether in
  Settings, under the server status option.
- **Container mounts no longer crowd the disk list.** The per-container
  filesystems Docker, Podman, containerd and Kubernetes mount under
  `/var/lib/...` (shm, overlay layers, pod volumes) are hidden from the
  status bar disk readout and from Fleet facts' disk columns. The
  runtime's state directory itself still shows when it is its own volume.
- **A cut-off directory scan says so clearly.** When *Find largest
  directories* hits its 20 second limit, a highlighted note explains that
  the list is incomplete and why du can be slow (hover for details), and
  *Type du into the terminal* puts the same scan without the limit on the
  prompt, ready to run with Enter.

### Status bar

- **Right-click the status bar to choose what it shows:** workspaces,
  session count, forwards, broadcast, focused host, and each host stat
  (CPU / load, memory, disk, users, failed units) separately; host stats
  polling can be switched off from there too. Warnings (locked vault,
  issues, updates, sharing, VPN) and the version always show.

### Fleet

- **Gather facts table sorts by any column.** Click a header for
  ascending, again for descending, a third time back to host name;
  sizes, uptime and counts sort as numbers, hosts without a value go
  last. Groups keep their order and sort inside, and Copy / CSV /
  Markdown follow the table order.
- **Wide facts tables scroll sideways in view.** The horizontal
  scrollbar sits at the bottom of the window rather than under the last
  row, and the host column stays put while scrolling.
- **TLS warnings on a folder card can be cleared or re-checked.** *Clear*
  drops the marks of the listed hosts (card and tree badge) until their
  next check - for lab or self-signed certs nobody renews; *Check again*
  runs the TLS check on just those hosts. The card now shows host names
  for dynamic inventory hosts too, and lists every host on hover.
- **Find similar is easier to undo:** a *Show all* button next to the
  "Similar to" chip, and the chosen host's link turns into *Show all*.

### Local shells

- **The default local shell and its start directory stay on this
  machine.** Settings -> Local shell no longer travels with profile
  sync, so a WSL path or PowerShell choice made on Windows does not land
  on a Mac or Linux machine that pulls the profile. A value already set
  is kept on the machine it was set on. A saved local connection's own
  shell and directory are part of that connection and still sync.

### Connections

- **Host key and login prompts show above tool windows.** A host key to
  trust or a password / OTP asked for during a Fleet run (Gather facts,
  TLS, Compare, Copy SSH key) or from System status used to open behind
  that window, so the run seemed to hang.

---

## [0.105.0] - Fleet tools, processes and services, and a tidier pane header

### Fleet tools

- **Select a folder, or several connections, and the right pane offers
  the tools that work on many hosts at once** - no right-click needed
  (the same entries are in the right-click menu too):
  - **Gather facts**: tick what you want to know (CPU, memory, disks,
    virtualization, OS, kernel, uptime, time sync, pending and security
    updates, reboot required, failed units, addresses, DNS, listening
    ports), or pick a preset - *Sizing* or *Patch day*. Everything runs
    read-only, 8 hosts at a time. The report groups hosts by size
    ("4 cores / 8 GiB ×14"), and *Find similar* on a row keeps the
    servers built like that one - same cores and RAM, the same mount
    points with sizes within 5% - handy when ordering new ones to match.
    Each mount point gets its own column (up to six) plus a disk total,
    and exports carry sizes as plain numbers so a spreadsheet can sort
    and sum them.
    *Copy table* pastes into Excel, Teams or Outlook as a real table;
    there is also CSV export and Markdown. A custom column takes one
    read-only command of your own.
  - **Check TLS certificates** on the ports you name. Hosts you connect
    to by name get a "cert 9d" badge in the tree once a certificate has
    less than 14 days left.
  - **Compare file**: read one file on every host, see how many
    different versions exist, and diff any two side by side.
  - **Copy SSH key**: pick a key from your credentials, check which
    hosts already have it, then add it where it is missing, with a
    comment of your choice after it (the key's own comment or the
    credential's name by default). It only ever appends to
    `authorized_keys`, never removes a line, and skips root logins unless
    you allow them.
- The folder view keeps the last facts run as small cards: sizes, how
  many hosts need a reboot or have security updates, and certificates
  about to expire.

### System status

- **Processes and Services tabs.** Processes shows the top 5, 10 or 20 by CPU or
  memory, with terminate / kill behind a confirmation. Services lists
  failed, running or all units; opening one shows its last journal
  lines with restart / stop / start, a log tail on that unit, or
  `systemctl status` typed into the terminal for you to run.
- **"N failed" in the status bar** when a systemd unit has failed on the
  focused host; a click opens the Services tab. Nothing shows while all
  is well.
- **Colours when something is near its limit.** CPU load, memory and
  disk turn yellow, then red, in the status bar as they do in the
  popup. The disk figure now follows the fullest filesystem instead of
  only `/`, and inodes speak up the same way when they run out first.
- **Per filesystem "More"** in the popup: inode use, and *Find largest
  directories* (du, only on click, capped at 20 seconds).
- **Local shells get the status bar too**: WSL shows its distro's
  numbers, PowerShell and cmd read Windows directly (CPU as a percentage,
  since Windows has no load average), Linux and macOS read the machine.
  The shell's name ("WSL Ubuntu-24.04") leads the readout.
- Actions that need root try the connection's own password with sudo
  and ask for one only when that does not work.

### Terminal

- **Pane header, tidied.** The four copy buttons became one *Copy* menu,
  and packet capture, log tail, HTTP request, TLS certificate and port
  forwards moved into a *Tools* menu with a label next to each icon. A
  dot on Tools means something in it is running.
- **The broadcast toggle in the pane header leaves every group.** A pane
  in a named group used to stay lit and keep broadcasting after the
  click.

### Port forwards

- **Local forwards on an automatic port keep their port** across a
  restart, like SOCKS forwards already did, so a bookmark or an open
  browser tab keeps working.

### Android

- **Download update opens the APK in your browser**; Android installs it
  from there. The in-app download could not replace the app's own
  package.

---

## [0.104.0] - Bastion routing for cloud inventories, and cleaner LLM-built connections

### Dynamic inventory

- **Cloud servers without a public address connect through a bastion.**
  In a DigitalOcean, Hetzner, Scaleway, Linode, Vultr or AWS EC2 folder,
  pick one of the folder's own servers as the bastion: servers that only
  have a private address are reached through it, everything with a public
  address connects directly. The editor lists the provider's servers as
  soon as you pick the API token. The bastion can have its own login while
  the private servers keep the folder's.
- **New "Auto" hostname source**, the default for new cloud folders: the
  public IPv4 when a server has one, otherwise its private one. New
  folders used to start from the server name, which often does not
  resolve. Existing folders keep their setting.

### LLM integration

- **Connections an LLM creates can carry notes.** "Don't restart this one,
  finance still uses it" now lands in the connection's notes instead of
  being squeezed into tags. The approval dialog shows them.
- **Copy system prompt gives the same text the app sends to the LLM.**
  There used to be two versions and the copied one had fallen behind (no
  editing tools, older rules). Now there is one.
- **Fewer round trips when an LLM builds connections.** It opens the
  approval dialog as soon as the plan is ready, with its explanation
  already written next to it, instead of first asking "shall I save?" in
  chat. It also picks the credential named after the client, and asks
  when there is none rather than taking a generic one.
- **The approval dialog shows everything it will create**: the icon each
  connection gets, and which port forwards start by themselves.
- **Tunnels to a web UI get a free port and a bookmark** instead of a
  fixed port that may already be taken. The bookmark always opens the
  right port.
- **Tidier plans.** Creating the same folder twice is refused, and hosts
  that each repeat the same jump host are flagged, so they end up in a
  subfolder that carries it once.
- **Colours follow your tree.** New connections get icons in the same
  colour as their siblings, and if your folders already mark environments
  by colour, new ones follow suit. Where your tree has no such pattern,
  none is invented.

### Fixed

- **An LLM changing an existing folder's settings no longer wipes the
  rest of them.** Adding a jump host to a folder used to remove its user,
  credential and colour tag along the way.
- **Broadcast works in groups you create.** Typing into a session that
  was only in a named group (not the default one) reached no other pane.
- **Commands sent by broadcast get their timestamp in every pane**, not
  only in the one you typed in. A pane sitting in vim, htop or a similar
  full-screen program still gets none.
- **The window title names the pane you are in.** With a split tab it
  showed the first session's name; now it is the focused pane plus how
  many others share the tab, e.g. "web-04 +3".
- **Running a command on several dynamic hosts at once takes the same
  route as connecting to one.** It used to ignore jump hosts from an
  Ansible inventory.
- **The file pane's buttons no longer cover the path in a narrow
  window.** They move to a second row instead, and a long path shows its
  end - the directory you are in - rather than its start.
- **Sizes and transfer speeds say KB, MB and GB.** "95.0 M/s" could be
  read as megabits; it is megabytes, and now says so.
- **Port forwards line up with the connection form** instead of
  stretching across a wide window.

---

## [0.103.0] - Command timestamps, copy a command with its output, and a tidier Settings

### Added

- **When each command was run.** Settings -> Terminal -> "Show when each
  command was run" puts the time at the right edge of every command
  line, in SSH and local tabs. Times are recorded all the time, so
  switching it on also shows commands you ran earlier, and they stay put
  when a tab is detached, redocked, reloaded or left in the background.
  Enter inside vim, htop, nmtui, Claude Code and similar programs is not
  a command and gets no time.
- **Copy a command together with its output.** Rest the mouse at the
  right side of a command's output and a Copy button appears; it puts
  the prompt, the command and everything it printed on the clipboard,
  ready to paste into a message. Hovering the button shades exactly what
  will be copied. From the keyboard, Ctrl+Shift+Up/Down selects one
  command's block at a time and your usual copy key copies it. The
  button can be turned off in Settings -> Terminal.
- **Delete uploaded icons.** The icon picker's uploaded library can now
  remove every icon nothing uses in one go, or delete icons one by one
  or several at once with Ctrl-click. Items that used a deleted icon go
  back to the default one.
- **Import anything through an LLM.** Settings -> Import now points out
  that any other format (a CSV, a spreadsheet, an inventory file,
  another tool's export) can be handed to an LLM client with manage
  access, which stages the folders and connections for you to approve.

### Settings

- **Regrouped.** The side list now reads General, Terminal, Connections,
  Security, Data, Integrations and Diagnostics. The old Connection page
  held five unrelated things; the shells (in-app local shell, external
  terminal) and the window and startup options now have pages of their
  own. The terminal colour scheme sits next to the font instead of below
  every checkbox, and the server status readout moved to Appearance with
  the other status bar options.
- **Links land on the setting.** Opening Settings from an issue, the LLM
  share popover or the Import page scrolls to the setting in question
  and pulses it briefly.
- **Every page looks the same.** LLM access, Session sharing and Desktop
  integration were wider than the rest and not centred.
- **Shorter descriptions in Settings -> Terminal.**

### Fixed

- **Ctrl+K no longer opens connections twice.** After Ctrl-clicking a
  host, one Enter could open every marked host twice, or open a host the
  mouse had only passed over. Marking a host now also puts you back in
  the search box with the text selected, so the next name is typed
  straight over it.
- **Selected .part files are visible in the file pane.** The orange tint
  on partial and temp files hid the selection and the hover highlight.
- **The icon picker shows current use counts** and always opens ready to
  pick an icon, even if you were deleting icons the last time.

---

## [0.102.0] - A faster terminal and a colour-coded file list

### Added

- **Colours in the SFTP file list.** Folders are blue, hidden files are
  dimmed, and interrupted transfers (`.part`) and editor or browser
  leftovers (`.swp`, `.tmp`, `.crdownload`, `name~`) are marked with a
  "partial" or "temp" label. Archives, scripts, packet captures, config
  files and symlinks each get their own icon colour, and a file owned by
  someone other than the user you are logged in as shows its owner in
  orange. Each rule can be switched off from the new Colors menu at the
  end of the file pane toolbar; the choice is remembered on this machine.

### Fixed

- **Fast output no longer lags behind in the terminal.** A command that
  prints a lot at once (`seq 1 10000000`, a big log, `cat` of a large
  file) used to take about twice as long to appear on screen as it took
  to run, because every small piece of output was sent to the window
  separately. Output that arrives in a burst is now sent in larger
  pieces, and the terminal keeps up with the server. Typing and
  full-screen programs respond exactly as before. Applies to SSH and
  local tabs.

- **A clear error when a server has no working SFTP.** On some NAS
  firmware SSH works but SFTP does not (the server is set up to run an
  SFTP program it does not have), and opening the file pane failed with
  "error receiving version packet from server: server unexpectedly
  closed connection: unexpected EOF" - which reads like a network
  problem. It now says the server has no working SFTP subsystem, that
  SSH itself is fine, and whether the server closed or refused the SFTP
  channel. The original error is kept in brackets.

### opkssh

- **A browser sign-in gives up after 90 seconds instead of five
  minutes.** If the sign-in page is left alone, the connect or Sign in
  now fails after 90 s with "sign-in timed out" instead of waiting five
  minutes and then reporting "context deadline exceeded". Start it again
  if you needed longer. The Sign in now button on a credential also
  lines up with the fields below it instead of sitting at the far edge
  of the window.

---

## [0.101.0] - Faster file transfers you can resume, and warnings before things expire

### File transfers

- **SFTP is as fast as scp.** Transfers used to keep only two small
  requests in flight at a time, so the round trip to the server set the
  speed, not your link: on a host where scp managed 5 MB/s, ssh-tool
  stayed under half of that. Uploads and downloads now keep up to 64
  requests in flight and match scp. Folder transfers get the same speed.
- **An interrupted transfer picks up where it stopped.** A file now
  arrives as `name.part` and only takes its real name once every byte
  is there, so a cancelled or dropped transfer can no longer leave a
  cut-off file that looks complete. Transfer the same file again and it
  continues from the `.part`. Before continuing, the end of the `.part`
  is compared with the source, and if the source has changed in the
  meantime the transfer starts over instead of producing a mix of two
  files. Uploading over an existing file on the server now replaces it
  in one step.
- **Speed and time left.** Each transfer shows its current speed
  (averaged over the last few seconds, so it does not jump around) and
  an estimate of the time left. When it finishes, it shows the average
  speed. A transfer that stalls drops to 0 instead of showing its last
  speed.
- **Several transfers at once get a summary and Cancel all.** With two
  or more running, a line at the top shows the overall progress, the
  combined speed and the time left, plus a button to cancel them all.
  Finished transfers stay listed until the last one is done and then go
  together, so the overall percentage never goes backwards.
- **Shift-click and Delete in the file pane.** Shift-click selects a
  range the way it does in Explorer (Ctrl+Shift adds the range to what
  is already selected), and the Delete key deletes the selection after
  the usual confirmation.

### Issues and expiry warnings

- **The issues badge opens a list.** It used to show a count, with the
  details only in a hover tooltip, and clicking it opened a Settings
  page without saying which issue it was about. Now it opens a panel
  where each issue has a short explanation and a button that takes you
  to where it gets fixed.
- **Credentials about to expire show up there.** Any credential with an
  expiry date appears 14 days before it runs out, and in red once it
  has. Until now the only warning was a small label in the Credentials
  view.
- **So do opkssh certificates, measured against their own lifetime.**
  Some providers issue certificates for a few hours, others for a
  week, so a fixed number of days would not fit both. A certificate is
  flagged with a quarter of its lifetime left and marked urgent with a
  tenth left. For certificates opkssh issues without an end date, the
  end is the forced re-login set by "Max cert age".
- **Sign in now.** An opkssh certificate can be renewed on the spot,
  from the issues panel or from the credential itself, instead of
  waiting for the next connect to open the browser. While the sign-in
  is waiting for the browser the button turns into Cancel. If a connect
  is already waiting for the same sign-in, the click reuses it rather
  than opening a second browser tab.

### Fixed

- **A torn-off tab keeps its connection's name and icon.** A saved
  local connection (a WSL shell, for example) moved into its own window
  showed up as plain "wsl" with the default icon, and only looked right
  again after docking it back. The same happened after reloading the
  window. Every tab in a separate window, SSH ones included, was also
  missing its connection icon. Both are fixed.

---

## [0.100.3] - Three things that were not doing what they said

All three were found by using the app, and all three had been quietly
wrong for a while rather than newly broken.

### Fixed

- **Renaming a tab now changes the tab.** The new name was saved, but
  the tab bar rebuilds its label from the connections inside the tab and
  only fell back to the tab's own name when the tab had no panes at all
  - which a connected tab never is. The window title does read the name
  directly, so the rename showed up in the taskbar and nowhere else,
  which made it look like it had renamed the application. A renamed tab
  now keeps its name in the bar, across a restart, and inside a saved
  workspace; tabs you have not renamed still follow their connections.
- **The last open tabs no longer travel between machines.** Which tabs
  you have open describes one machine and is meant to stay there, kept
  out of the synced profile by name. When split-pane tabs arrived the
  snapshot's format changed, and the list of things to keep local was
  not updated with it, so since v0.99.0 the open-tab list has been
  syncing: pull on another machine and it would arrive with the
  first machine's tabs. Nothing failed, which is why it went unnoticed.
  The stale copy clears itself the first time you change a tab - your
  open tabs are not lost in the process.
- **Marked hosts stay visible in Ctrl+K.** With a full result list, the
  row of marked hosts was squeezed down to a couple of pixels while the
  footer still offered to connect them, so the only evidence of what you
  had marked was the count.

---

## [0.100.2] - Turning the package repositories on

No user-facing changes. v0.100.1 attached the apt and dnf repository
build to the release for the first time, and it got as far as signing
the finished trees before failing to publish them: the step set its git
identity in the wrong repository, so the commit had no author. One line,
fixed here.

What that run did prove, since the failure came after all of it: the
signing key imports from its secret and signs unattended, createrepo_c
and the dnf half work (neither could be tested locally), and retention
pulled the previous release's packages while correctly skipping older
tags that carry none.

The repositories went live with this release. Adding them looks like
this:

    # Debian / Ubuntu
    curl -fsSL https://repo.sshtool.app/ssh-tool.asc \
      | sudo gpg --dearmor -o /usr/share/keyrings/ssh-tool.gpg
    echo 'deb [signed-by=/usr/share/keyrings/ssh-tool.gpg] https://repo.sshtool.app/deb stable main' \
      | sudo tee /etc/apt/sources.list.d/ssh-tool.list

The landing page at https://repo.sshtool.app has the dnf instructions
too. The .rpm targets Fedora - RHEL 10 and its rebuilds
have no webkitgtk6.0 package, so it will not install there.

---

## [0.100.1] - Things that were there but would not show themselves

Small fixes, all from using the app rather than from a test suite, and
most of the same shape: the feature worked, but its result was invisible
or its target was not what you expected.

### Added

- **Rename a tab** from its right-click menu. A tab is named after the
  connection it opened, which is no help when half a dozen of them are
  local shells with the same name. A renamed tab keeps its name across a
  restart and inside a saved workspace.
- **The password prompt names the account.** It said which host was
  asking but not which user, so with several connections opening at once
  there was nothing to say whose password it wanted. Now
  "user@host:port". The tray notification says the same.

### Fixed

- **A new folder is shown, not just created.** Creating one looked like
  it did nothing: the tree reloaded and no folder appeared. It had been
  created, inside whichever folder was selected, and a collapsed parent
  never rendered the new row. New connections always revealed
  themselves; folders now do too.
- **Clicking the empty space below the tree deselects.** Without it, a
  folder selected earlier stayed selected while looking like nothing
  was - so "New folder" put the next one inside it, invisibly.
- **The create prompts say where the item will land**, e.g. "Folder
  name? (in Work / Acme)" or "(at the top level)". Where things go
  has not changed; it is just no longer a guess.
- **Ctrl+click marks dynamic-inventory hosts too.** On a Hetzner,
  Proxmox or AWS host from a dynamic folder it did nothing - worse, it
  fell through to an ordinary click and connected. The two kinds look
  identical in the list, so there was no way to tell why one row marked
  and the next one opened.
- **Escape clears the search before it closes the palette.** Marking
  hosts is meant to work across several searches, but the obvious way to
  start the next one threw the set away. A second Escape, on an empty
  box, closes as before. Marked hosts now also show as chips above the
  footer, each removable, so a set collected across searches stays
  visible.

---

## [0.100.0] - Linux packages, tunnels that open themselves, focus that lands

Version one hundred, and still 0.x - `v1.0.0` waits for Wails v3 to
leave prerelease, not for the app to feel finished. Between 0.1.0 and
here: opkssh certificate auth, eight dynamic-inventory providers,
userspace WireGuard, five importers, an Android build, and a rather
large number of bugs that only showed up on someone else's machine.

This release is a good example of the last part. Three of its fixes came
from ordinary use rather than from a test: a rename field that would not
let the mouse select text, a second session that opened without a
cursor, and a bookmark that could not be written down because its tunnel
picks a new port on every run.

It also brings proper Linux packages. `.deb`, `.rpm` and `.pkg.tar.zst`
are attached to the release, so installing is one command instead of
downloading a binary and placing it yourself - each one installed,
verified and removed on a real system before it shipped. apt and dnf
repositories are next, which will make upgrades arrive the way every
other package on the machine does.

### Added

- **Bookmarks on local port forwards.** A local (-L) forward could only
  be used by copying `localhost:<port>` into a browser by hand;
  bookmarks existed but were reserved for SOCKS proxies. Local forwards
  now take them too, in the tunnel popover, the forwards list and the
  quick palette. The "Open URL" prompt starts filled in with the
  forward's own address rather than a bare `https://`.
- **Bookmarks work on tunnels that pick their own port.** A forward set
  to port 0 gets a different port on every run, so a saved bookmark
  cannot contain the number. Bookmarks now take a `{port}` placeholder
  (and `{host}`), filled in with the real value each time one is opened;
  it is prefilled for you on auto-port forwards. Useful on fixed-port
  forwards too, where it means changing the port later does not break
  every bookmark that referred to it.
- **Per-forward browser choice.** Each local or dynamic forward picks
  how its bookmarks open: your normal browser, a throwaway isolated
  profile, or a dedicated profile that remembers logins. The default is
  unchanged behaviour for both kinds - your own browser for a local
  forward, an isolated one for a SOCKS proxy. The dedicated profile is
  the one to choose when two tunnels reach the same software on
  different servers and one keeps logging you out of the other.
- **Local shells start in a sensible directory.** New `Start in
  directory` setting, with a per-connection override on local-shell
  connections. Empty means your home directory.
- **Open several hosts at once from the palette.** Ctrl+Enter or
  Ctrl+click marks connections in the Ctrl+K palette; Enter then
  connects all of them. Marks survive retyping the query, so a set can
  be collected across several searches. Hosts are dialled one after
  another, because vault, host-key and password prompts are modal and
  would otherwise stack up from different hosts at once.

### Fixed

- **The second session you open gets the cursor.** Since v0.97, opening
  a connection while another was already up left the new terminal
  unfocused - you had to click it before typing. The guard that stops a
  background session stealing the keyboard was matching any focused text
  field, and xterm's own focus target is a textarea, so every terminal
  looked to every other terminal like a field in use.
- **Switching to the terminal view focuses it.** Arriving from Settings
  or the toolbar button left the keyboard nowhere. This one was never
  wired up rather than broken recently.
- **Typing in the palette no longer lands in a terminal.** Opening a
  connection, pressing Ctrl+K again and typing the next host could send
  those keystrokes into the session that had just come up. v0.97 fixed
  the case where the palette stayed open throughout; this fixes the
  rest. A connecting terminal polls for up to 600ms to take the
  keyboard, and the palette closes before the connection it started is
  dialled, so looking at the document for evidence of typing was never
  going to be reliable - with several sessions opening, whichever poll
  finished last simply won. Palettes and dialogs now hold the keyboard
  explicitly for as long as they are open.
- **Renaming with F2 lets you select the text.** Dragging across the
  rename field started dragging the row instead of selecting what you
  were trying to overwrite - most annoying right after cloning a
  connection, where selecting "Copy of ..." is the entire point.
- **Local shells no longer open in the install directory.** They
  inherited the app's working directory, so on Windows a WSL shell
  started in `/mnt/c/Users/<you>/AppData/Local/Programs/ssh-tool`. WSL
  needs its own `--cd` flag for this - a working directory alone cannot
  reach the Linux home, since every Windows path maps to some `/mnt/...`
  path.

### Packaging

- **Linux packages ship with releases.** `.deb`, `.rpm` and
  `.pkg.tar.zst` are now built in CI and attached to every release,
  named with their version and architecture. Each was installed,
  verified and removed on a real system first - Fedora 44, Ubuntu 24.04
  and CachyOS. Note the `.rpm` targets Fedora: RHEL 10 and its rebuilds
  have no `webkitgtk6.0` package at all, so it will not install there.
- **The RPM no longer carries the build machine's hostname.** nfpm
  stamps `os.Hostname()` into the header unless told otherwise, so
  `rpm -qi` showed the maintainer's machine name.
- **One category in the launcher entry.** The desktop file listed both
  Network and Development as main categories, which can list the app
  twice in a menu.

### Internal

- apt and dnf repository publishing is wired into the release workflow
  and gated on a signing-key secret, so it stays dormant until the key
  exists. It serves the same package files the release carries rather
  than rebuilding them. See `docs/TODO.md`.

---

## [0.99.1] - Split tabs that come back, and workspaces you can actually save

### Added

- **Split tabs survive a restart.** Workspaces and reopen-last-session
  both kept only the pane you happened to be looking at, so a tab split
  four ways came back as one terminal and the arrangement was gone. Both
  now save the whole tab: which panes, where each one sits, how wide it
  is, and whether it was showing a terminal or the SFTP browser. A tab
  split three ways reopens split three ways, at the sizes you left it.

  Panes sharing one connection (a terminal with SFTP alongside it)
  reconnect once, not twice, so restoring a workspace does not quietly
  double the session count on your hosts. If a single host is down when
  a workspace opens, that pane is dropped and the rest of the tab comes
  back rather than the whole tab being lost.

  Workspaces saved before this release still open, and are upgraded the
  next time you save them.

- **Tooltips on the session toolbar appear as you reach them.** The
  toolbar is a row of unlabelled icons - copy host, copy password,
  packet capture, log tail, port forwards - and the built-in tooltip
  took about a second to show, which meant hovering and waiting to find
  the button you wanted. They now appear almost immediately, and once
  one is up, moving along the row shows the rest with no delay at all.

### Fixed

- **Saving an edited workspace was a dead end.** The only option was
  "Save current as…", and typing the name the workspace already had
  failed with a database error instead of saving. Reusing a name now
  offers to replace that workspace, the menu leads with "Save changes"
  for the one you have open, and every workspace in the list has a save
  button that writes the current tabs into it. The overwrite action
  existed all along, buried in Settings - Workspaces; it is now where
  the work happens.

---

## [0.98.0] - Terminal output that lines up, and links that open in your browser

### Fixed

- **Full-screen TUIs no longer tear themselves apart.** Long sessions in
  a terminal tab drifted into overlapping rows, swallowed characters and
  borders in the wrong column. The PTY is read in fixed blocks, and a
  terminal query that happened to straddle one of those boundaries was
  passed through to the renderer half-parsed instead of being filtered
  out, which killed its parser mid-stream. The filter now carries state
  across blocks, so where the read happens to land no longer matters.
  Anything that redraws continuously - Claude Code, htop, a text editor -
  hit this regularly; a plain shell almost never did, which is why it
  looked random.

- **Emoji stop pushing everything one column to the right.** Table
  borders walked sideways and the character after an emoji was eaten
  ("bug open" arriving as "bug op en"). The terminal measured
  characters with Unicode 6 widths from 2010, while the programs drawing
  those tables measure them the modern way; each emoji cost a column.
  CJK and Cyrillic were never affected, which made the damage look
  arbitrary. Also fixed for the emoji that are only wide when a variation
  selector follows - the warning sign, gear, heart and a dozen more -
  which are narrow even under the newer table but drawn wide by every
  current terminal.

- **"Press c to copy" now actually copies.** A program running in the
  terminal has exactly one way to reach your clipboard, and we were
  discarding it. Tools reported success while nothing was copied and
  there was nothing to paste. Clipboard READS stay refused: they would
  let any command on any host you are connected to read whatever you
  copied last, which is often a password.

- **Clicking a link opens your browser instead of taking over the
  window.** Some links prompted "Do you want to navigate to..." and, on
  OK, replaced the whole app with a remote page - no back button, no way
  out but a restart. Two separate holes: links a program marks up
  explicitly were falling through to the terminal library's own
  navigation prompt, and for the rest the WebView was racing us, which
  short URLs survived and long ones did not. Both now go to the system
  browser. If opening fails the URL is copied instead, with a notice, so
  a click never does nothing.

- **Ctrl+click no longer leaves text selected or overwrites your
  clipboard.** Returning from the browser left a selection behind, and in
  Linux copy mode - where selecting copies - opening a link replaced
  whatever you had copied, including something a terminal program had
  just put there.

- **Long OAuth logins work on Windows.** URLs past a few hundred
  characters never reached the browser at all: they were handed to a
  legacy Windows helper that re-parsed them and gave up on the query
  string. Short links always worked, so this only showed up on sign-in
  pages.

### Added

- **The app window stays on the app.** If anything tries to navigate the
  window somewhere else, it opens in your browser instead. The app is
  drawn by a browser engine, so a stray navigation would otherwise
  discard the running UI entirely.

### Known issues

- A URL that a program breaks across lines *itself* - printing a newline
  and indenting the rest, rather than letting the terminal wrap it -
  stays clickable only on its first line. Terminal-wrapped URLs are
  unaffected, and links a program marks up explicitly carry the whole
  address however they are displayed.

## [0.97.0] - A "+" on the tab strip, and the keyboard stays where you put it

### Added

- **A "+" at the end of the tab strip.** Starting a tab meant knowing
  where else in the window to look. It opens a short menu rather than
  spawning something on the spot: "Connect to..." first, which opens the
  same quick palette as Ctrl+K, then a local shell named after whichever
  one you actually use - "New PowerShell", "New bash". Ctrl+click or
  middle click skips the menu and opens the shell straight away, the way
  a browser's "+" does. The menu shows the shortcut beside each entry, so
  it works its own way out of a job.

### Fixed

- **Typing no longer lands in a terminal you are not looking at.** Open a
  connection from Ctrl+K, press Ctrl+K again while it is still
  connecting, and start typing: the keystrokes went to the session that
  had just come up in the background rather than to the palette in front
  of you. Connecting is asynchronous and the terminal claimed the
  keyboard whenever it finished, without checking whether you had moved
  on in the meantime. It now leaves the keyboard alone whenever a palette,
  a dialog or any text field has it.

## [0.96.0] - Windows Defender, and a way back from a dev build

### Fixed

- **Windows Defender no longer removes the download.** Defender's cloud
  model classified the v0.95.0 Windows binary as
  `Trojan:Win32/Sabsik.FL.A!ml` and deleted it on arrival. Nothing in the
  binary was ever malicious - that verdict comes from a machine-learning
  classifier, and the pattern it matched was how v0.95.0 created its
  Start Menu shortcut: it ran `powershell.exe` with
  `-ExecutionPolicy Bypass` against a script dropped into `%TEMP%`, which
  used `WScript.Shell` to write a `.lnk` into the Start Menu, with the
  console window hidden. Each of those is ordinary installer behaviour,
  but together, inside one unsigned executable, they are also the
  textbook description of malware installing itself. The shortcut is now
  created by calling the Windows shell directly (`IShellLink`), which is
  what the PowerShell wrapper was doing underneath anyway - no script, no
  temp file, no spawned process.

  Worth knowing if you hit this on v0.95.0: the file only tripped the
  check when it arrived from the internet, so a copy that was already on
  disk kept working, which made it look intermittent. If Defender removed
  yours, download again on this version.

- **A development build can update to a release again.** Running a build
  from the source tree, the update check would offer the new version and
  then refuse the download outright: "this is a development build, not a
  release". The refusal was protecting something real, since installing a
  release over your own build destroys it, but it left no way forward
  inside the app. It is now a confirmation rather than a wall - it says
  what will be overwritten, and proceeds if you agree. Only relevant if
  you build ssh-tool yourself.

---

## [0.95.0] - It installs itself now, and notices when it has moved

### Added

- **ssh-tool offers to install itself.** Run the downloaded binary and it
  asks, once, whether to add itself to your applications menu (Start Menu
  on Windows). Saying yes copies it to `~/.local/bin` or
  `%LOCALAPPDATA%\Programs\ssh-tool`, writes the launcher entry and the
  icon, and offers to restart from the installed copy. No root, no
  administrator rights, and the binary stays yours - so the in-app
  updater keeps working, which a system package would take away.
- **Settings > Desktop integration** is the permanent home for all of
  this: install, uninstall, the file manager's right-click menu, and the
  `ssh-tool://` link handler. They used to be in three different places,
  one of them filed under an import format.
- **A prompt you can turn off.** The install question carries a "Don't ask
  again" tickbox, and the same switch lives in Settings. It is asked after
  the vault is open and the tree has loaded - never in the middle of
  something you were typing.
- **It notices when a registration is pointing at the wrong copy.** Every
  desktop registration stores an absolute path, so moving the binary
  leaves them launching whatever used to be there - working right up until
  that file is deleted, then failing silently. ssh-tool now reads those
  paths back, says which are stale, and offers to re-point them.
  Installing re-points the ones that already exist automatically. The MCP
  entry is only reported, never rewritten: it lives in Claude Desktop's
  config, not ours.
- **Upgrades are offered as upgrades.** Running a newer download while an
  older copy is installed says so, naming the version it would replace -
  rather than asking to "add" an entry that already exists. Without that,
  a launcher still pointing at the old binary quietly undoes the upgrade
  the next time you click the icon.
- **A status-bar badge** for problems that persist until fixed, so a stale
  handler is visible without opening Settings. Click it to land on the
  setting that repairs it.
- **Launching a second copy says so.** Double-clicking a freshly
  downloaded build while one is already running used to hand over silently
  and exit, which looks exactly like a broken download. It now names the
  version and where it was launched from.

### Fixed

- **The window and tray icon on KDE.** The desktop entry has to be named
  after the Wayland app-id, which Wails derives as `org.wails.ssh-tool` -
  the launcher found our entry by other means and drew the icon, while the
  window and tray fell back to a generic placeholder. Read straight off
  the running window, not guessed.
- **The tray tooltip said "wails".** The label and the tooltip are
  different properties on Linux, and KDE reads the label.
- **Light/dark now follows the KDE setting.** WebKitGTK derives
  `prefers-color-scheme` from the GTK theme, which KDE does not feed it,
  so the app kept whichever palette it started in. ssh-tool now reads the
  desktop's colour scheme through the xdg portal, and watches for changes
  itself - the upstream watcher listens on the GNOME namespace only, so on
  KDE the signal arrived and was discarded.
- **The updater refuses to overwrite a package-managed install** and says
  why, rather than failing on permissions - or worse, succeeding as root
  and having the next `pacman -Syu` silently undo the update.
- **Development builds never replace your working copy.** A build from the
  source tree will not install itself over the one you use, though it can
  still create an entry where none exists.

### Notes

- Distro packages (.deb / .rpm / pacman) build from this repo but are not
  attached to releases yet - the .deb and .rpm have not been installed on
  a real Debian or Fedora machine, and an untested package is worse than
  none. An AUR recipe is ready to publish. See `docs/TODO.md`.
- Linux still needs GTK 4 and WebKitGTK 6.0 installed; they are
  deliberately not bundled. The README says which package to install, and
  a missing library now produces an explanation rather than a loader
  error.

---

## [0.94.0] - The LLM bridge gives connections the right icon

### Added

- **The LLM can set icons on the connections it creates**, instead of
  leaving a batch of twenty generic rows to be walked by hand afterwards.
  Both kinds work: the built-in icons (with a palette colour) and the
  images you uploaded yourself.
- **It follows what the target folder already does.** If every connection
  in a folder wears the same icon - typically a customer logo - new ones
  get that icon too. If the folder instead uses different icons per role
  (db-01 with a database, nfs-01 with a disk), it reads the role out of
  each new server's own name and picks the same way. A folder with no
  settled convention gets no icons at all, and an icon is never guessed
  from a hostname when you did not ask for one.
- **Uploaded icons are offered by what already wears them** ("used by:
  web-01, web-02"), because an uploaded icon has no name of its own -
  only an id. So "give these the same icon as the web servers" works.
- **Cloning a folder icon down onto connections is deliberately not a
  thing.** An icon tells connections in a folder apart, and forty
  identical rows would defeat the point.

### Changed

- **The manage grant now says it ends when you quit.** It never survived
  a restart - that is the design, since a grant that writes to your whole
  connection tree should not come back on its own - but the only mention
  was a parenthetical, so finding it off after a restart looked like a
  fault. The popover, Settings and the user guide now state it plainly.

---

## [0.93.0] - Wails beta.18, and a secure store that admits failure

### Changed

- **Wails v3 moves from beta.8 to beta.18.** Ten nightly releases of
  upstream fixes, of which four reach this app: GTK4 Linux no longer
  drops custom-protocol and file-association launch arguments (the
  deep-link path), Windows ICO tray icons render correctly and follow
  the taskbar theme, macOS names Control-letter key presses properly,
  and a Calloc leak on Linux and macOS is gone.

### Fixed

- **Android biometric unlock now tells you when the Keystore fails,
  instead of looking like it was never set up.** The secure store used
  to swallow every error: a passphrase that failed to save reported
  success, and a keystore that could not be read was indistinguishable
  from having no stored passphrase at all. Either way the app quietly
  offered the passphrase field with no hint that anything had gone
  wrong. Failures now carry a reason across the native bridge, and
  "nothing stored" is a separate answer from "the read failed".

  Verified on device: cold start, fingerprint unlock, and passphrase
  unlock all confirmed against the new bridge.

---

## [0.92.0] - Rename with F2, and the LLM bridge can edit

### Added

- **F2 renames a connection or folder in place.** The name becomes a
  field in the tree row itself: Enter saves, Escape abandons, and the
  text starts selected so typing replaces it. F2 on the next row carries
  straight on, which is the point when renaming several things in a row.
  Works on a single selection only - a rename is one name.
- **The LLM bridge can change existing connections, not only create
  them.** `edit_connection` renames a connection, changes its host, user
  or port, swaps its credential or network profile, or moves it to
  another folder. Only the fields it passes change. `rename_folder` does
  the same for a folder name. Both stage into the same plan as the
  create tools and are written by the same all-or-nothing commit.
- **Making a connection inherit from its folder is now expressible.**
  An edit can REMOVE a per-connection setting so it falls back to the
  folder's - previously the only way to set a credential was to create
  the connection with it, and there was no way to take one off.
- **The approval modal shows changes to existing items** as
  `field: old -> new`, above the list of things being created. An edit
  overwrites a row you already depend on, so it should not sit below a
  long list of additions where it can be scrolled past.
- **The plan warns when every connection in a folder repeats the same
  credential or network profile**, suggesting it belongs on the folder
  instead. Inheritance is the reason the folder tree exists, but nothing
  pointed it out, and repeating a credential on each connection turns a
  later rotation into N edits instead of one. Only unanimous folders are
  flagged: where some connections differ, those differences are the
  point.

### Fixed

- **Cloning a connection now copies its icon.** The icon lives in its
  own columns rather than in the struct the clone copied, so a cloned
  connection silently came out with the default one.
- **The Ctrl+K palette shows custom icons.** It drew only the generic
  type icon, so a host deliberately marked with a colour or an uploaded
  picture looked like every other host - in the one view where scanning
  the list is the whole interaction. A row with its own icon keeps the
  colour you chose; the label still turns green when a session is live.

---

## [0.91.0] - SFTP file view docks in the pane

### Changed

- **The SFTP file view no longer covers your session.** It docks inside
  the SFTP pane, under the listing, instead of opening as a modal over
  the whole window. The browser opens as a split beside the terminal,
  so the modal was covering the very shell you opened the file for -
  reading a README or a config while typing next door was impossible
  without closing it first. Drag the divider between the listing and
  the preview to resize it, or double-click the divider to reset to
  half; the height is remembered as a share of the pane, so it survives
  a resize.
- The full-window view is still there for a long config in a short
  split: **Expand** sends the file to it, **Dock** brings it back.
  Switching either way asks first if you have unsaved changes.
- Escape no longer closes the file view when it is docked - it only
  leaves edit mode. The key reaches the view whenever focus happens to
  sit in it, and closing a file you are reading beside your shell would
  be a trap. The full-window view still closes on Escape.
- Keyboard focus stays in the terminal when a docked file opens. The
  docked view takes focus only when you click into it, which is what
  makes typing in the shell while reading a file work at all.

### Fixed

- The divider between the listing and the file view no longer sticks to
  the cursor after you release the mouse.
- The two buttons that move a file between the docked and full-window
  views are now labelled Expand and Dock. They were a pair of diagonal
  arrows that are not actually opposites - both are bidirectional - so
  the control that undid the expand looked identical to the one that
  performed it.
- **No more emoji in the interface.** Eight were left, in the HTTP
  modal, port forwards, the folder picker, the host-key warning, the
  import banner and the icon picker. Emoji render from the system font,
  so the same button looked different on Windows, Linux, macOS and
  Android - and the project's own rules had banned them everywhere else
  already.

### Documentation

- Audited every doc against the source. The Go version was wrong in
  four places, three documents still advertised the OS-keychain vault
  unlock that was removed in v0.12.8, the architecture diagram showed a
  schema 14 versions stale, and it listed an event that has never
  existed. The data model stopped at schema v11 while its own header
  said v25 - the eight tables and six columns added since are now
  documented. The internal package layout was missing twelve packages
  and a fifth importer.
- Recorded the three traps the v0.90.0 file viewer walked into, in
  `docs/gotchas.md`: a lexer whose decorating pass rewrites markup an
  earlier pass emitted, a file's line terminator breaking every
  line-anchored regex, and a Svelte `$effect` tracking the state it
  writes rather than only what it reads.

---

## [0.90.0] - SFTP browser: quick view, editing, path bar

### Added

- **Quick view for remote files.** Press Enter, double-click, or use the
  new View button to read a file without downloading it. Syntax
  highlighting covers what you actually open over SFTP: YAML, INI and
  conf files, JSON, shell, Python and Dockerfiles, plus log output with
  levels and timestamps coloured. Binary files are detected and refused
  rather than rendered as noise, and anything over 256 KB opens
  truncated with a banner saying so.
- **Editing.** The same view switches to an editable buffer with the
  highlighting still applied. Ctrl+S saves, Escape leaves edit mode, and
  closing with unsaved changes asks first. Saving keeps the file's
  permission bits and its original line endings, and is refused outright
  if the file changed on the server since you opened it - no silent
  overwrite of someone else's work. The write is not atomic, so an
  interrupted save leaves a truncated file, same as any editor working
  in place over SFTP.
- **JSON formatting.** A Format button pretty-prints a JSON document in
  the viewer. It is a view toggle only - editing always works on the raw
  file, so looking at a file can never rewrite it.
- **Editable path bar.** The breadcrumbs now double as a field: click
  the pencil, paste a path, press Enter. Absolute paths, relative ones,
  `~` and `~/sub` all work.
- **Owner column.** The listing shows `user:group` alongside Mode. SFTP
  itself only carries numeric ids, so names are resolved from the host's
  `/etc/passwd` and `/etc/group`, read once per session over the SFTP
  channel (so it works on hosts that refuse an exec channel). Accounts
  that live only in LDAP or SSSD stay numeric, which is the honest
  answer rather than a guess.
- **Line-ending awareness.** A CRLF badge marks a file with Windows line
  endings. MIXED means the file has both, and the offending lines are
  flagged in the gutter - usually a defect worth fixing rather than a
  convention.
- **Follow the shell.** The browser can track the directory your shell
  is in, off by default and set per pane. It needs the prompt to emit
  OSC 7; the user guide has the one-liner for bash and zsh. The reverse,
  cd here, types the directory into the terminal and moves focus there
  but does not press Enter - you confirm the command yourself.

### Fixed

- **A CRLF file could hang the preview on "Loading".** A YAML list item
  ending in CR made one of the highlighters throw, which took the whole
  render down while leaving the loading state on screen. Line splitting
  now handles all three terminators, and a failure in any highlighter
  degrades that single line to plain text instead of losing the file.
- **`~/sub` paths failed to open.** Only a bare `~` was expanded; a
  tilde with a subdirectory was passed through literally and the listing
  failed.
- **A plain `Dockerfile` was highlighted as a shell script.** It now has
  its own lexer, and `*.Dockerfile` names are recognised too.

---

## [0.89.1] - Biometric unlock fix (Android)

### Fixed

- **Biometric vault unlock on Android works again.** The v0.89.0 fix for
  the app hanging in the background reused a single bridge for the whole
  process, which meant it no longer held a reference to the on-screen
  activity - and the system biometric prompt needs one. Every unlock
  attempt failed with an activity error before the fingerprint prompt
  could appear. The bridge now tracks the current activity separately,
  including across a rotation, so the prompt shows and the stored
  passphrase unlocks the vault as before. Desktop was never affected.

---

## [0.89.0] - Audit insights, and text selection on mobile

### Added

- **Insights, a summary above the audit log.** Tiles for events, SSH
  connects, time connected, average and longest session, and failures;
  an activity sparkline and an hour-of-day histogram; top hosts by time
  spent and top actions by count. Pick a window of 7, 30 or 90 days, or
  all time. Clicking an action or a failure fills the Filter box, so the
  summary leads into the table instead of being a dead end. Everything
  is computed over the whole log for the chosen window - not over the
  page the table happens to have loaded, which would have reported "the
  last 200 events" under a "last 30 days" heading.

- **A breakdown of what the LLM did, by approval gate.** Every MCP
  action already recorded whether it ran with your approval, ran
  unattended because you opted out of prompts, was an allowlisted
  read-only tool, or was denied - but nothing added it up, so the one
  question worth asking ("how much of this ran without me") meant
  reading the table row by row. Now it is a bar and a chip per gate.

- **Selecting terminal text with a finger.** Long-press enters selection
  mode: the keyboard drops out of the way, dragging moves the end of the
  selection, and a toolbar offers Copy, Select all and Cancel. There was
  previously no way to do this at all - a touch focused the terminal and
  a drag scrolled.

- **Security toggles are recorded when they change.** Turning LLM
  activity logging, command-output logging, the MCP bridge or session
  sharing on or off now writes an audit row with the previous value as
  well as the new one.

### Fixed

- **Disconnects are recorded however a session ends.** Only clicking
  Disconnect used to write one. A session that ended because the server
  hung up, the network dropped, a tab closed, or the app quit left a
  connect with nothing to pair it against - so "time connected" was
  measured from a small fraction of real usage, and dynamic-inventory
  hosts, which are almost never closed by clicking Disconnect, were
  missing almost entirely. Sessions still open at quit are recorded too.
  Rows already in the log cannot be repaired, so the panel says outright
  when its totals are a lower bound.

- **A window where LLM logging was switched off says so.** An unmarked
  gap in the log is indistinguishable from a stretch where nothing
  happened, which is the one thing an audit trail must not be. When the
  toggle was flipped off inside the window you are looking at, the panel
  now says the counts are a floor rather than a total.

- **Android: the app no longer becomes unrecoverable after being
  backgrounded.** Coming back to it could leave the launcher icon doing
  nothing, recents unable to restore it, and swiping the task away no
  help - only a force stop cleared it. Three methods the Wails runtime
  calls on our Android bridge were missing, including the two that let
  the Go side run work on the main thread; without them a main-thread
  request never completed and blocked everything behind it, while the
  foreground service kept the process alive. Our own teardown made it
  worse by shutting the Go runtime down whenever the activity was
  destroyed, even though the process lives on.

- **Android: the app is 16 KB page compatible.** Recent devices warned
  at install that it was not. Android 15+ ships hardware with 16 KB
  memory pages, and the native library was still aligned to the old
  4 KB - a warning today, but a device with those pages could not have
  loaded it at all.

- **Android: the text selection toolbar is usable in portrait.** Its
  buttons wrapped onto a row that fell off the bottom of the screen, so
  Copy was only reachable in landscape.

- **The write-ahead log no longer grows without bound.** A 480 KB
  audit.db could sit next to a 4 MB audit.db-wal, and a clean shutdown
  did not reclaim it: SQLite's automatic checkpoint copies data back
  into the database but then reuses the log file rather than shortening
  it, so it stays at its high-water mark. Both databases are now
  truncated on close and every half hour. No data was ever at risk -
  this is disk space and startup time.

---

## [0.88.0] - Dynamic hosts, fully wired

### Added

- **The dynamic host pane now has the same Quick actions as a saved
  connection.** Host, user, password, ssh command and Launch in system
  terminal, instead of the lone Copy host button it had before. The
  username, password and ssh command resolve through the folder cascade,
  so a copied ssh line reproduces what Connect actually does rather than
  guessing from the inventory row.

### Fixed

- **The copy buttons work on dynamic inventory hosts.** Copy host, user,
  password and ssh command, plus Launch in system terminal, silently did
  nothing on any host that came from Proxmox, Hetzner, AWS or any other
  inventory provider - the buttons were visible and clickable and simply
  had no effect. They resolve the pane's connection, and a dynamic host
  has no saved connection row to resolve. Splitting and reconnecting a
  dynamic pane had been fixed the same way before; this covers the rest.

- **"No password" now explains itself.** Copying a password from a
  key-authenticated host answered `credential is not a password
  (kind=key)`. It now names the auth method - SSH key, agent, opkssh
  certificate, API token - so the message reads as information rather
  than a malfunction, which is what it always was: pressing the button on
  a key-auth host is a reasonable thing to do.

- **Error hints no longer show raw JSON.** Some copy hints displayed the
  internal `{"message":...,"kind":"RuntimeError"}` envelope instead of
  the message inside it. The hints are also larger and wrap properly now
  that they carry a sentence rather than the word "copied".

- **The dynamic host header lines up with the connection header.** It sat
  flush against the tab bar with its buttons riding the top of the row,
  while the saved-connection pane had proper spacing and a sticky,
  underlined header. Both now look the same.

---

## [0.87.2] - Quieter log

### Fixed

- **The app log no longer fills with scrollback diagnostics.** Debug
  output left over from tracking down the v0.87.1 fix was writing a line
  every time a tab went to the background. Removed; the fix itself is
  unchanged.

---

## [0.87.1] - Scrollback that stays where you left it

### Fixed

- **A backgrounded tab no longer loses scrollback.** Leaving a terminal
  in the background long enough - a Claude Code session, say - and then
  scrolling up could show earlier output missing. The visible screen was
  always correct; only the history above it lost lines. Releasing a
  hidden tab's scrollback to save memory is undone by replaying the
  backend buffer, and for a full-screen program that replay could not
  rebuild what was dropped. A tab that holds history above its viewport
  now keeps it; one that does not - which is what the memory saving was
  measured against - still gives it back.
- **Local shells now use the same output delivery path as SSH.** The
  local terminal read output in smaller chunks than the SSH path, which
  put it on a different (and less strictly ordered) event route inside
  the webview. This is why the scrollback loss reproduced in a local tab
  but not over SSH to the same machine.
- **Replayed history resyncs to a sequence boundary,** so a buffer that
  was trimmed mid-escape no longer feeds the terminal a partial one.

---

## [0.87.0] - Wireshark's dissectors, and a vault that says it is locked

### Added

- **tshark as an alternate capture engine.** Where the remote has
  `tshark`, the capture can run it instead of tcpdump: Wireshark's
  dissectors name the application protocol - TLSv1.3, DNS, HTTP, QUIC -
  where tcpdump's brief output can only say tcp/udp, and every row
  carries a readable per-packet summary. The engine picker appears only
  when BOTH tools are installed; with one, it is simply used. The title
  bar names whichever is running.
- **The Decode tab works under tshark too.** All twelve protocols the
  tcpdump path decodes - DHCP, DNS, ARP, ICMP, TLS SNI, HTTP, NTP, SNMP,
  SSH, LDAP, SMB, MQTT - are now read from named dissector fields, so a
  DHCP DORA exchange still groups by transaction id at a glance. This is
  more accurate than the tcpdump path, which regexes a payload dump.
  "Verbose (decode)" is not needed under tshark, and says so.
- **Three more capture insights.** The live analyzer now also flags a
  **path MTU too small** (ICMP fragmentation-needed, with the advertised
  next-hop MTU where the router includes it - the fault where ping works
  and every large transfer hangs), a **duplicate IP address** (two MAC
  addresses claiming one IP, which presents as random connection drops
  rather than a config error), and a **DNS query with no answer** (every
  lookup stalls to the client's own timeout, so it reads as general
  slowness). A SERVFAIL counts as an answer; only silence is reported.
- **A locked vault is now visible.** VaultGate's "Skip (memory only)"
  lets you into the app with the vault still locked, and nothing said so
  until a credential reveal or an SSH connect failed. A "Vault locked"
  pill now sits in the status bar, the credentials list carries a banner
  above the tree, and the Settings vault section offers Unlock when
  locked instead of only ever offering Lock. All three re-open the
  unlock prompt; the view you were on stays where it was.
- **Container logs work without docker-group membership.** A user who
  cannot reach the daemon directly used to get an empty container picker
  with no explanation - indistinguishable from "nothing running", even
  though the log stream itself would have worked. The probe now reports
  whether the engine needs sudo, or is unreachable entirely, and says
  which, quoting the daemon's own message.

### Fixed

- **Captures did not exclude their own SSH traffic behind NAT.** The
  exclusion filter was built from the client socket's address, which
  behind NAT is a private one the server never sees - so it matched
  nothing and the capture fed on its own output, which is what drove
  the "high packet rate" warning. The address is now taken from the
  server, which is the side that has to match it. Only the control
  connection is dropped: other SSH sessions, including ones sharing your
  public address, stay visible.

### Changed

- **Proxmox base URL is checked before the token is sent.** The field
  decides which host receives your API token, so it now rejects URLs
  that cannot be what you meant (no scheme, a non-http(s) scheme,
  embedded credentials, a query string) and shows where the token will
  actually go as you type. Plain http is allowed but warns that the
  token crosses the network in clear text. Private and localhost
  addresses stay fully supported - a Proxmox cluster normally lives on
  a LAN.
- **A saved password alongside key auth now warns.** SSH tries the key
  first and falls back to the password if the server rejects it, so a
  host impersonating yours can fail the key on purpose and collect the
  password. The connection detail explains this in place of the plain
  "password saved" note, including when the key is inherited from a
  folder.
- **API tokens are no longer offered as SSH credentials.** They exist
  for the dynamic-inventory providers (Proxmox, Hetzner, ...) and cannot
  authenticate an SSH session, so picking one only produced a connection
  that failed at connect time. One already saved on a connection stays
  listed, so an existing config does not lose its reference.
- **A failed capture now says why.** "Process exited with status 1" is
  replaced by the tool's own first error line - a rejected filter, an
  unusable interface - instead of a bare exit code.

---

## [0.86.0] - Ghost broadcast members

### Added

- The MCP bridge now sends usage instructions to the client when it connects,
  so Claude Code (or any MCP client) learns how the bridge works without you
  pasting anything into the session. It covers the grant levels and that only
  you can hand them out, the live-session tools, and the fact that
  provisioning is staged into a plan and written only after you approve
  commit_plan. This is about discoverability, not security: the approval
  modal, the grant split and the dangerous-command check remain the actual
  boundaries, and none of them trust this text.

### Fixed

- Ending sessions that came from a dynamic inventory (Proxmox, Hetzner,
  DigitalOcean, Linode, Vultr, Scaleway, AWS EC2, Ansible) left them in
  their broadcast groups. Broadcast a batch of dynamic hosts, end them
  with Ctrl-D, and the status-bar badge kept counting every one of them:
  24 members against a single live session, with the Broadcast Manager
  reading "24 of 1 selected". The dynamic connect path has its own
  session-close hook, a near-copy of the saved-connection one, and it was
  the only one of the three that never dropped the session from the
  broadcast groups. Fan-out to a dead id was harmless, so nothing broke -
  the counters were just permanently wrong. The eviction now lives in one
  helper that all three close paths call, and a test parses the source to
  reject any close hook that skips it.

## [0.85.0] - Half a gigabyte back

### Changed

- **A tab you are not looking at gives its scrollback back.** With many
  sessions open this was where the memory went: twenty SSH tabs, each with
  a full 5000-line buffer, measured 1105 MB - and nineteen of those
  terminals were not even on screen. A backgrounded tab now releases its
  xterm buffer and replays from the backend when you return, which takes
  the same twenty tabs to 596 MB. The session keeps running throughout;
  only the on-screen history is dropped, and it comes back when you do.
  New setting under Settings -> Terminal, "Release background scrollback
  (s)": 15s by default, 0 to release the moment a tab is hidden, -1 to
  turn the whole thing off and keep every buffer as before.
- **More history survives a detach, reload or background release.** The
  backend keeps 1 MB per session now instead of 256 KB - roughly 8000
  lines rather than 2000 - so a returning tab no longer comes back visibly
  shorter than it was.
- **Replayed history starts at a whole line.** The buffer used to be cut at
  an exact byte, leaving the first line chopped mid-word, which looked like
  corrupted output rather than history scrolling off the top.
- **The status bar's shared-session counters carry their grant level.** The
  MCP counter was always blue and the browser-share counter always green,
  whatever the sessions behind them allowed - so "3" looked identical
  whether all three were read-only or one was auto-running commands. Both
  now take the loudest of the sessions they stand for: yellow when a
  command needs approval, red when one is auto-running, and yellow when a
  browser guest can type. The tooltips say which.
- **opkssh "Max cert age" is stored in seconds.** It was whole hours with a
  1h floor, which made the one refresh control that actually applies
  impossible to test without waiting an hour. Values like `90m` or `5m` now
  survive being saved. Existing credentials keep working.

### Added

- **Per-line delay for a multi-line initial command.** A pause, in
  milliseconds, between the lines of a connection's initial command -
  inheritable from a folder like the command itself. Needed when a line
  hands the terminal to a different shell: after `sudo su - deploy`, the
  lines that follow were being read by the shell on its way out instead of
  the one that just started. Defaults to 0, so nothing changes until you
  set it.

### Removed

- **The opkssh "Refresh threshold" field.** It could never fire. It
  measures the time left before a certificate's expiry, and upstream opkssh
  does not issue certificates with one - it hardcodes "no expiry", and the
  lifetime in a server's provider config is a rule the server applies when
  checking a sign-in, never a date stamped into the cert. Worse than
  useless: setting it at or above the assumed lifetime forced a browser
  login on every connect. "Max cert age" is now the only refresh control,
  which is what was doing the work all along.

---

## [0.84.0] - One sign-in for the whole folder

### Added

- **The app theme can follow your desktop.** "Follow system" joins Mocha,
  Latte and High contrast under Appearance, switching with the OS light /
  dark setting as it changes. App chrome only: terminal colours stay on
  their own preference, since a terminal scheme is chosen for contrast
  against shell output rather than to match window decorations.
- **Hosts waiting their turn now say so.** A bulk connect runs four at a
  time; the rest used to sit there showing nothing at all, which was
  indistinguishable from the click not having worked. They are marked as
  queued from the moment you press Connect, and can be cancelled from the
  queue - one cancel drops every host still waiting in that batch.

### Fixed

- **Connecting a folder of opkssh hosts opens one browser sign-in, not
  one per host.** Every connect used to check the certificate store,
  find it empty, and start its own OIDC login. Only the first could bind
  the callback port, so connecting 25 hosts meant 25 browser tabs and 24
  failures - and the one sign-in that did succeed had always been enough
  for all of them. Connects on the same credential now queue behind a
  single sign-in and share its certificate.
- **A certificate is no longer thrown away when the vault is locked.**
  The store refuses to write while locked, and that error was being
  discarded, so the next connect found nothing and opened the browser
  again. The certificate is now kept in memory for the session, which
  means one sign-in per app run rather than one per host. Unlock the
  vault and it persists for its full validity, as before.
- **Cancel works during a sign-in, from any host.** You cannot tell which
  host owns the browser tab, so Cancel now ends the sign-in whichever one
  you press it on - including a host still queued - and cancels the hosts
  waiting behind it rather than handing the sign-in to the next in line.
  Dynamic hosts had no Cancel button at all; they do now.
- **Dynamic hosts show what a connect is doing.** Stages the app already
  reported - dialling, handshaking, opening the shell, and now waiting for
  a browser sign-in - never reached anything opened from a dynamic folder.
  They appear in the tree and in the host pane, wherever the connect was
  started from.
- **A downloaded update installs itself.** Downloading an update and
  closing the app instead of restarting used to strand it: Windows cannot
  overwrite its own running binary, so the swap was left to a helper that
  never ran, and the next launch offered - and re-downloaded - the same
  version. The pending update is now applied at the next launch, and a
  download interrupted the same way is resumed rather than re-fetched.
- **"Restart and install" restarts on Linux and macOS.** It closed the app
  and left the user to find the icon again.

---

## [0.83.0] - Background connections, and finding the tab you already have

### Added

- **Connections can open straight into the background.** Tick "Open in the
  background" on a connection and it connects as usual, but its tab stays
  out of the tab bar - for the sessions that exist to run rather than to be
  watched: a keepalive loop, a tail, a watcher. Works for SSH and local
  shells alike. Nothing is lost: the session is live, output keeps
  arriving, and the bar shows a count of hidden tabs that brings them back
  in one click.
- **Hide a tab on demand.** Right-click a tab for "Hide tab (keeps
  running)", or hide a whole selection at once. Same deal - the session
  carries on, only the bar entry goes away.
- **The quick palette finds open tabs.** Searching a host you are already
  on used to match its connection and open a second session; now the tab
  you already have comes first, and Enter jumps to it. Hidden tabs are
  found too, and jumping to one brings it back. Matches on the tab title,
  its group, and the hosts inside it.

### Fixed

- **The vault prompt remembers when you decline auto-unlock.** "Remember on
  this machine" came back ticked at every prompt, which is the wrong
  default on a shared or jump box. Your last choice now sticks, per
  machine.
- **The tab context menu stays inside the window.** With several tabs
  selected the menu is long enough to run off the bottom and right edges;
  it now flips, clamps, and scrolls when it has to. The grid picker got the
  same treatment for short windows.

---

## [0.82.0] - A third of the memory, and tabs you can act on in bulk

### Fixed

- **Large sessions use far less memory.** With around 27 tabs open the app
  was holding roughly 1.8 GB; the same session now sits near 0.6 GB, and the
  GPU share of that drops from 1.3 GB to 0.44 GB. Every tab stays open and
  keeps its scrollback exactly as before - what changed is that a terminal
  you are not looking at no longer keeps a GPU renderer alive just to draw
  nothing. Switching back is unchanged.
- **Reopening a large session no longer loses dynamic hosts.** Restoring
  ~25 inventory hosts would quietly drop a few, or claim a host was "not in
  the inventory anymore" when it plainly was. Those hosts now get the same
  automatic retry saved connections have always had, and the inventory is
  fetched once per folder instead of once per host, which is what made a
  busy provider look like a missing host.
- **Local PowerShell connections run their command again.** The command was
  printed and then left sitting there until you pressed Enter yourself.
  WSL and the Unix shells were never affected.
- **A long command no longer hides the connection name.** Local rows show
  their command as a subtitle, and a long one pushed the name out of the
  row. It is now shortened, with the full text on hover.
- **LLM-opened inventory hosts show as connected.** A session the LLM
  opened on a dynamic host left its tree row looking idle - no green dot,
  no live count on the folder - no matter how many were up.
- **Clearing a tab's group name works.** Submitting an empty name did
  nothing; type "-" to clear, as the prompt now says.

### Added

- **Select several tabs and act on them at once.** Ctrl/Cmd-click or
  Shift-click to select, then right-click for the bulk actions: add or
  remove from broadcast, share with an LLM at any grant level, merge, or
  close. A plain click clears the selection, and the menu says whether an
  action applies to the whole selection or just the tab you clicked.
- **Merge selected tabs into a grid.** Pick a layout from a preview that
  shows the real proportions - including which columns end up taller when
  the count does not divide evenly.
- **MCP setup is one block with a shell and scope picker.** Windows and WSL
  were two separate commands split across the page. The scope picker is the
  important part: the default `claude mcp add` registers the server for one
  directory only, which is why the connector goes missing in other
  projects. Paths with spaces are now quoted correctly, and every snippet
  has a copy button.

### Changed

- Tab context menu grouped, with icons and destructive actions in red.
  "Ungroup tabs" is now "Split panes into separate tabs" - it never had
  anything to do with group names.

---

## [0.81.0] - Splitting panes takes one gesture and comes out even

### Added

- **Dragging a tab shows the split drop zones straight away.** Grabbing the
  tab you were already on used to show nothing to drop onto - you had to
  first hover another tab's label to bring it up, which was an invisible
  extra step. The drop zones are now live from the moment the drag starts.
  Hovering a specific tab still works and is still the way to aim at a
  particular one. Abandoning a drag puts you back on the tab you started
  from.
- **New panes divide the row equally.** Adding a third pane used to halve
  one of the existing two, leaving one wide pane and two narrow ones. Three
  panes now come out as three equal columns, four as four, and so on. If you
  have resized a row by hand, it is left exactly as you set it.
- **Copy buttons on the MCP setup commands.** The Claude Code, WSL, and LM
  Studio snippets in Settings each have a copy button now, instead of having
  to select a long path or a multi-line config by hand.

### Fixed

- **Dynamic-inventory hosts show the same connected marker as saved ones.**
  The bar on the right that marks the row behind the focused pane never
  appeared on inventory hosts, so a connected dynamic host still looked
  different from a connected pinned one.
- Dynamic entries keep a stable identity across a folder refresh, so a
  refresh cannot detach a connected session from its row.

---

## [0.80.0] - The robot icon shows how much the LLM can do

### Added

- **The robot icon is now colour-coded by what the LLM is allowed to do.**
  Sharing a session with an LLM has three levels, but the icon looked the
  same for all of them - a read-only share and a full auto-run share were
  indistinguishable at a glance. The colour now carries that: blue for read
  only, yellow for read + run (where every command still waits for your
  approval), and red for auto-run / YOLO, where commands execute without
  asking and only catastrophic ones stop for confirmation. Hovering spells
  the level out instead of just saying the session is shared.
- A collapsed tab shows the riskiest level among its panes, so a YOLO
  session cannot hide behind a read-only one.

### Fixed

- **Connecting to a dynamic-inventory host now shows up in the tree.** The
  row kept displaying the hollow reachability circle after you connected, so
  there was no way to tell a host you could reach from one you were actually
  on. It now switches to the same filled green dot that saved connections
  have always used.
- Folder badges count live dynamic sessions too. A folder whose only open
  session was a dynamic host showed no live count at all.

---

## [0.79.1] - Reconnect works on dynamic-inventory hosts

### Fixed

- **Reconnect now works on dynamic-inventory hosts.** On a server that came
  from Proxmox, Hetzner, or any other inventory folder, the Reconnect button
  in a dropped pane did nothing at all - no error, no attempt. Pinned
  connections were fine, which is what made it look like a display quirk
  rather than a dead button. Splitting a pane on such a host was broken the
  same way and just as quietly.
- **Auto-reconnect applies to dynamic-inventory hosts too.** If a folder had
  auto-reconnect switched on, its dynamic hosts inherited the setting and
  then ignored it - only saved connections ever retried. A dropped inventory
  host now retries with the same backoff and restores the port forwards that
  were running, exactly like a pinned one.
- A failed reconnect or split now says so in a toast instead of failing
  silently.

### Changed

- Moved to Wails v3.0.0-beta.8 (from beta.3). The desktop shell now delivers
  events to the UI in the order they were sent and applies backpressure when
  the UI falls behind, which is the class of problem that used to make a
  large burst of terminal output render out of sequence. Terminal throughput
  measured unchanged. Also brings upstream fixes for unreadable native menus
  on Windows 10 1809 / Server 2019 and Dock bouncing on macOS when a window
  asks for attention.

---

## [0.79.0] - File transfer for the LLM; taskbar progress; Claude Desktop

### Added

- **The LLM can finally move files.** Three new MCP tools: `list_files` and
  `read_file` browse and read over SFTP instead of shelling out to `ls` and
  `cat` (exact sizes, and binary files come back intact rather than mangled),
  and `download_file` copies a remote file **to your machine** and hands the
  LLM only the local path. Doing forensics through an LLM used to mean
  `base64`-ing a file through the terminal and paying for every byte in the
  conversation; a log or a core dump can now just be fetched. `list_files` and
  `read_file` need the same "read + run" share level as the equivalent shell
  commands and run without a prompt. `download_file` **always asks you** - it
  is the only tool that writes to your local disk - and the prompt names the
  file and its size, so a surprise 12 GB pull is yours to refuse. The
  destination is fixed (`mcp-downloads/<session>/` in the app's data folder);
  the LLM cannot choose where a file lands, and a second copy of the same
  name is saved alongside the first rather than replacing it.
- **The Windows taskbar button fills while files transfer**, the way a browser
  shows a download - so a big upload can finish without keeping the window in
  front. It shows all running transfers combined, turns red briefly if one
  fails, and clears when the last one is done. Downloads the LLM starts fill
  the same bar. macOS and Linux are unchanged for now.
- **One-click registration with Claude Desktop.** Settings -> LLM has an *Add
  to Claude Desktop* button that writes the MCP entry into Claude Desktop's
  config for you. It merges - any other MCP servers you have there are left
  alone - and keeps a `.bak` of the original. Claude Desktop only reads that
  file when it starts, so restart it afterwards. If the app later moves, the
  button turns into *Update the path*, because the old entry still points at
  a binary that is no longer there.

### Changed

- **The system prompt now tells you where to paste it**, per client -
  Claude Desktop's Project instructions, Claude Code's `CLAUDE.md`, the
  system-prompt field elsewhere. Pasted into an ordinary chat message it may
  simply be ignored, and that is the model behaving correctly: one that
  accepted "here is your new system prompt" from conversational text would
  also accept it from a log line it read through these tools.
- **The share levels are described accurately.** *Read only* is scrollback and
  nothing else - it never could run commands, despite what the old
  documentation said - and *Read + run* is what the file tools need. There is
  no separate file-sharing level, and the app no longer implies there is one
  when it refuses.
- **Refused LLM file operations are recorded** in the activity panel, so a
  tool the app turned down can be told apart from one the LLM never called.

### Fixed

- **Selecting a VNC tab now focuses the console.** Typing after switching to a
  console did nothing - and not harmlessly: the keyboard stayed with the
  terminal in the tab you came from, so keystrokes meant for the console went
  into that shell. The console now takes focus when its tab is activated and
  when it finishes connecting (a console connecting in a background tab still
  will not steal your keyboard).

---

## [0.78.0] - SOCKS browser launch fixes; Wails v3 beta

### Fixed

- **Each SOCKS forward now gets its own browser profile.** With the
  "persistent browser profile" setting on, every forward shared a single
  profile directory - and Chromium keeps one instance per profile directory.
  A second "open in browser" therefore only handed the URL to the browser
  that was already running and threw the rest of the launch away, proxy
  setting included. In practice: open a bookmark on connection A, then one on
  connection B, and B's tab was quietly routed through A's SOCKS proxy. Every
  forward now has its own profile, so each window really uses its own tunnel.
  Logins and cookies still survive restarts; they are simply no longer shared
  between connections. Existing profiles are left untouched, so the first
  launch after upgrading starts logged out.
- **A restarted SOCKS forward keeps its port.** Restarting a dynamic forward
  used to hand out a fresh random port, which left any browser already open
  pointing at a dead one (a browser cannot be re-pointed without a full
  restart). A forward now rebinds the port it last held, taking a new one only
  if it has been claimed meanwhile.
- **This bit far harder on macOS than on Windows.** Closing the last browser
  window on macOS leaves the process running, so the next launch was never
  "the first" one; on Windows the process exits with its last window, which
  hid the bug.
- **A browser pinned in Settings as an `.app` bundle now works on macOS.**
  `/Applications/Brave Browser.app` is a directory, so launching it failed and
  the app silently fell back to whatever browser it found first (usually
  Edge). The path is now resolved to the executable inside the bundle. Pasting
  the inner binary path still works.
- **Proxy errors say what actually went wrong.** The SOCKS server used to tell
  the browser "connected" before it had opened the connection on the far side,
  so a closed port or unresolvable host arrived as a bare connection reset -
  an empty page in the browser, "Recv failure" in curl. It now answers with
  the real reason (connection refused, host unreachable, network unreachable),
  and the app log names the destination that failed.

### Internal

- Moved to Wails v3.0.0-beta.3 (from alpha2.117). Wails v3 left alpha on
  2026-08-02. No source changes were needed; the version pin in the release
  workflow moves with it. Notable upstream fixes now included: ordered event
  delivery, system tray defaults and popup auto-hide, macOS frameless corner
  radius, Windows dark-mode menu readability.
- Versioning stays on `0.x`: `v1.0.0` waits for a stable Wails `v3.0.0`, not
  a beta.
- Icon generation pins `-macfilename ""`. The beta CLI defaults that path to
  `build/darwin/icon.icns`, which broke every build job; macOS keeps its
  committed icon.

## [0.77.1] - macOS icon sizing

### Fixed

- **macOS dock icon is now the same look and size whether the app is running
  or not.** v0.77.0 gave the not-running icon a dark squircle backing, but the
  running app draws the transparent PNG directly, so the two states still
  differed (small dark tile vs large transparent logo). Both now use the
  transparent logo, enlarged to fill the dock tile so it matches the size of
  neighbouring apps. The icon source (`build/appicon.svg`) carries the enlarged
  artwork; the squircle variant was dropped.

## [0.77.0] - Liveness probe stops holding VPN tunnels up; macOS icon

### Fixed

- **Liveness probe no longer keeps a WireGuard tunnel alive after the last
  SSH session closes.** The status-dot probe rides a connection's tunnel to
  test reachability, but it was also renewing the tunnel's idle-stop timer on
  every probe. A tunnel that an SSH session had brought up therefore stayed up
  for as long as the folder stayed expanded, so closing every session did not
  bring the VPN down - the tunnel lingered minutes past its last real use. The
  probe now only rides an existing tunnel; once the last session closes, the
  tunnel reaches its 2-minute idle-stop regardless of expanded folders, and a
  WG-only host behind a stopped tunnel simply shows no dot (unknown) rather
  than being kept online just to stay lit.
- **macOS dock icon is now consistent whether the app is running or not.** The
  icon had a transparent background, so macOS painted its own grey rounded
  backing when the app was not running and none while it was - two different
  looks. The macOS icon now ships a solid dark rounded (squircle) background,
  so it looks the same in both states. Windows and Linux keep their
  transparent icons, matching each platform's convention.

### Added

- **Setting: "Keep the WireGuard tunnel warm while probing"** (Settings ->
  Liveness, off by default). When on, the liveness probe keeps an open tunnel
  up while its folder stays expanded, so it is ready for a quick reconnect - at
  the cost of the VPN staying up with no active session. The probe still never
  brings a tunnel up on its own; it only maintains one a session established.

### Internal

- The icon source vector now lives in the repo (`build/appicon.svg` master and
  `build/appicon-macos.svg` for the squircle build), so future icon changes
  regenerate from one source instead of tracing a raster.

## [0.76.0] - Smarter log tail: parsing, filter language, container logs

### Added

- **Container logs.** The live log tail can now follow a Docker or Podman
  container, or a whole Compose stack, next to journalctl and tail -F. The
  engine is auto-detected (Docker preferred, else Podman) and the
  container / compose sources appear only when one is present. Pick a running
  container from a dropdown (name - image) to follow `<engine> logs -f`, or a
  Compose project to follow `<engine> compose -p <project> logs -f` - every
  service at once, each line prefixed with its service name. A refresh button
  re-lists. A detached container tail re-attaches with its identity.
- **Parsed / Raw view.** The tail now understands its lines instead of just
  scrolling them. *Parsed* (default) detects the format - JSON logs,
  journald/syslog, nginx/apache access (level from the HTTP status), or a level
  keyword in plain lines - and colours each row by severity with a level tag.
  *Raw* shows the exact bytes the host sent, for copy-paste fidelity or when a
  format guess is off. A Compose `service | ...` prefix is peeled off and the
  inner line classified normally, so colours survive Compose output.
- **Smart filter with autocomplete.** The filter box still greps (a bare word
  is a case-insensitive substring), but also speaks a small query language,
  terms combined with AND: `level>=warn` / `level=error` (severity compare),
  `status=500` / `method=POST` (parsed-field match), `-noise` / `!noise`
  (exclude), and `"quoted phrase"`. Typing offers autocomplete for keys, level
  values, and real field values seen in the current lines (Tab / Enter accepts).
  A malformed query degrades to a plain substring match - it never blanks the
  view.
- **Group similar.** A toggle (Parsed view) collapses repeated lines that
  differ only by variables - numbers, IPs, ids, quoted values - into one row
  with an `xN` count, so a flapping message stops burying a lone new error.

## [0.75.0] - Cloud sync: Dropbox, OneDrive, Google Drive

### Added

- **Cloud-storage sync backends.** Encrypted profile sync now targets
  consumer cloud storage in addition to WebDAV and SFTP: **Dropbox**,
  **OneDrive**, and **Google Drive**. Pick one under Settings - Sync -
  Transport, connect once in the browser, and push/pull works exactly as
  before. As with every backend, the cloud provider only ever stores the
  sealed snapshot ciphertext plus a tiny plaintext version marker - it never
  sees your connections or secrets.
  - Sign-in is OAuth with PKCE and a loopback redirect: click Connect, a
    browser tab opens, you authorize, and the refresh token is kept in this
    machine's vault. You supply your own app credentials (see below), so there
    is no shared app or rate limit - the sync runs entirely through your own
    cloud account.
  - **Dropbox:** create a Scoped, App-folder app in the Dropbox App Console,
    enable the `files.content.read` / `files.content.write` scopes, add the
    redirect URI the panel shows, and paste the app key. Configurable app
    folder.
  - **OneDrive:** register a public-client (Mobile and desktop) app in the
    Azure Portal with the `Files.ReadWrite.AppFolder` + `offline_access`
    permissions, add the redirect URI, and paste the Application (client) ID.
    An account-type selector covers **personal**, **work / school**, or
    **either** accounts, so a business-only OneDrive works too.
  - **Google Drive:** create a Desktop-app OAuth client in the Google Cloud
    Console with the `drive.appdata` scope, then paste the client ID **and**
    client secret. Google requires a secret even for a Desktop app; it is not
    confidential for an installed app but is kept in this machine's vault.
  - The exact redirect URI to register is shown in each panel with a Copy
    button (Google accepts any loopback port automatically, so it needs no
    registration).
  > OneDrive has not yet been verified against a live account - it shares the
  > tested Dropbox/Google sign-in and transport plumbing, but treat it as beta
  > and report anything off.

### Fixed

- **Sync generation is now tracked per backend.** The version counter used to
  be global, so pushing to a second backend (say Dropbox) made the first
  (WebDAV) report a false "this machine is ahead". Each backend now tracks its
  own remote independently; switching backends no longer triggers a spurious
  ahead/behind or a needless force-push. Existing WebDAV syncs keep their
  counter unchanged.
- **The sync passphrase now lives in one place.** It seals the snapshot on
  every backend, but each transport panel used to have its own passphrase
  field writing the same value - so a wrong entry in one panel could silently
  break pulls on another. It is now a single field at the top of the Sync
  section, and changing an existing passphrase asks for confirmation first
  (it invalidates pulls of snapshots sealed with the old one until re-pushed).

---

## [0.74.0] - Snippet variables, live log tail, liveness probe, forwards survive reconnect

### Added

- **Snippet variables.** A snippet body can now carry `${var}` or
  `${var:default}` placeholders. When you fire a snippet that has them, the
  palette prompts for each value (defaults pre-filled) before sending - so a
  snippet like `journalctl -u ${svc} --since ${since:-1h}` asks for the unit
  and time instead of being edited by hand every time. Snippets with no
  placeholders send exactly as before. The values are ad-hoc and never stored;
  no secrets pass through them.
- **Snippet button in the pane toolbar.** The snippet palette had only the
  `Ctrl+Shift+P` shortcut, which wasn't discoverable. There's now an explicit
  snippets button in each pane's tools group.
- **Default snippets + one-click load.** A fresh install seeds a small starter
  set of diagnostic/docker snippets. Existing installs can add them anytime with
  **Load defaults** in Settings -> Snippets (it skips any you already have).
- **Live log tail.** A new toolbar button streams `journalctl -f` (whole
  journal or a unit) or `tail -F` on a file from the target host, with a
  client-side substring filter to narrow the flood and auto-scroll that sticks
  to the bottom while following. It auto-reconnects the stream if it drops while
  the session is still up, and can detach into its own window so you can watch
  logs while typing (closing the window ends the tail).
- **Liveness probe for expanded folders.** Turn on
  **Settings -> Network -> Liveness probe** to see a reachability dot on
  connection rows inside folders you have open: a TCP connect to the SSH port
  shows green (reachable) or red (unreachable); hosts that aren't probed stay
  blank. Only connections in currently-expanded folders are probed (re-checked
  on a configurable interval, default 60s), so it stays cheap even with hundreds
  of connections. It routes through a connection's WireGuard profile or an
  already-open bastion when there is one, and never brings a tunnel or bastion
  up just to probe. Any folder can opt out in its settings, and a separate
  toggle extends probing to dynamic-inventory hosts (only entries the provider
  reports as running).

### Fixed / Changed

- **Port forwards survive a session reconnect.** When a connection's first hop
  dropped and auto-reconnect brought the session back, only forwards marked
  "auto-start" used to come back - a manually-started forward was silently
  lost. Now every forward that was running is restored onto the reconnected
  session, and the forward list shows a "reconnecting" state during the
  retry window instead of just "stopped". (Requires the session's
  auto-reconnect to be on; with it off, nothing reconnects, same as before.)
- **tcpdump no longer floods itself with SSH traffic over WireGuard.** The
  built-in "exclude the SSH control connection" filter relied on a remote shell
  variable that came back empty over a WireGuard hop (and under sudo), so the
  capture drowned in thousands of port-22 packets. The exclusion is now computed
  from the live SSH connection, so it works whether you reached the host
  directly or through a tunnel.

---

## [0.73.1] - WireGuard survives another VPN; terminal-copy toast on macOS

### Fixed

- **Built-in WireGuard keeps working under another VPN that takes over
  routing.** When a second VPN was active - notably a UniFi Identity "TUN
  Mode" split tunnel, which installs a `0.0.0.0/0` default route with a lower
  metric than your real adapter - the userspace WireGuard tunnel's handshake
  was routed into that VPN and dropped, so it never connected. A new setting,
  **Settings -> Network -> "Bind WireGuard to the physical network adapter"**
  (off by default), sends the tunnel's traffic straight out your real network
  adapter, bypassing the hijacking route. With it on, the auto-mode "is this
  host reachable directly?" probe also dials from the physical adapter, so a
  host that only looks reachable *through* the other VPN is no longer mistaken
  for directly reachable and the WireGuard tunnel is used as intended. Running
  tunnels restart when you toggle it. NetBird and Tailscale are unaffected -
  they run their own tunnel adapter and don't use this path.

- **WireGuard transfer counters update live.** The rx/tx (and last-handshake)
  figures on a network profile were captured once at connect and never
  refreshed, so they sat at 0 even while traffic flowed. They now refresh a
  few times a minute while the Network settings are open and a tunnel is up.

- **Copying from the terminal shows the "Copied" toast on macOS.** With the
  Mac copy/paste mode, Cmd+C copied the selection but the confirmation toast
  never appeared, because the macOS WebView's built-in Cmd+C bypassed our key
  handler. The toast now fires on the actual copy event, so it shows whichever
  path performs the copy.

---

## [0.73.0] - Let an LLM build connections from a pasted server list

### Added

- **LLM bulk provisioning (plan-then-commit).** With the MCP bridge on, the
  "Share with LLM" popover has a new **Allow manage (create connections)**
  toggle. When it is on, a connected LLM can turn a pasted list of servers into
  new folders, connections, port forwards and SOCKS bookmarks for you - for
  example "these ten hosts go through bastion 1.2.3.4 as admin, on credential
  'prod-key', each with a SOCKS proxy". The LLM stages the whole structure and
  then asks you to approve it in one modal that shows the full tree (host, user,
  via bastion, network profile, credential NAME); on approval everything is
  written in a single all-or-nothing transaction, on reject nothing is written.
  The grant is off by default and never persisted - it dies with the app.

- The LLM **never sets or sees a secret**. A connection (and its inline bastion)
  can only reference an EXISTING vault credential by id - the new
  `list_credentials` tool returns credential names and kinds only, never secret
  material. Creating vault credentials is out of scope by design.

- Folder defaults: `set_folder_settings` lets the LLM put a shared jump host,
  credential, network profile, user, port or initial command on a folder so its
  connections inherit them instead of repeating the same values on every host -
  the natural way to wire up a batch that all sit behind the same bastion.

- The manage grant also has a home in **Settings -> LLM (MCP) access** (an
  "Allow manage (create connections)" toggle), so you can turn it on without an
  open session - provisioning never needs one.

- New MCP tools behind the manage grant: `list_folders`, `list_credentials`,
  `list_network_profiles`, `create_folder`, `set_folder_settings`,
  `create_connection`, `create_forward`, `set_socks_bookmarks`, `commit_plan`,
  `discard_plan`. The copy-to-LLM system prompt documents the workflow so a
  pasted prompt teaches the model how to use it.

---

## [0.72.4] - macOS tray icon no longer tries to quit the app

### Fixed

- **Clicking the macOS menu-bar (tray) icon no longer tries to quit the
  app.** Hiding to the tray hid the window, and because macOS terminates an
  app after its last window closes, that looked like a quit - popping the
  "disconnect and quit?" confirmation when SSH sessions were live. On macOS
  the tray toggle, close-to-tray and minimise-to-tray now hide the whole app
  (like Cmd+H) instead of the window, which keeps it alive in the menu bar;
  clicking the icon again brings it back. Windows and Linux are unchanged.

---

## [0.72.3] - Copy works on macOS

### Fixed

- **Copy buttons work on macOS.** Copying the LLM system prompt (and other
  copy actions in dialogs and popovers) failed on macOS with "clipboard
  unavailable" - the mac WebView refuses the browser clipboard API outside a
  narrow set of contexts. All copy paths now go through the native clipboard
  first (the same route the terminal copy already used) and only fall back to
  the browser API, so they work the same on Windows, Linux and macOS.

### Notes

- macOS OS notifications still require a signed, notarized `.app` and the
  user granting notification permission; an unsigned build is refused by the
  system (`UNErrorDomain error 1`). This is a macOS signing requirement, not
  something the app can work around. Windows and Linux notifications are
  unaffected.

---

## [0.72.2] - Shift+Enter newline, notification click, decode copy, session restore

### Added

- **Copy button on every packet-decode block.** In a tcpdump capture's
  Decode tab, hovering a DHCP transaction (the whole
  DISCOVER -> OFFER -> REQUEST -> ACK exchange) or any other decoded packet
  (DNS, ARP, TLS, HTTP, NTP, SNMP, ...) shows a copy button. It writes the
  block in two clipboard flavours at once - the same way the batch-exec
  "Copy all" does - so Teams / Slack / Outlook keep the formatting (a bold
  header line plus a code block of the fields) while editors and shells get
  the plain-text twin.

### Fixed

- **Shift+Enter inserts a newline instead of submitting** in a terminal
  pane, so multi-line input in tools like Claude Code works without reaching
  for Alt+Enter. The terminal was sending the same carriage return for both
  Shift+Enter and a plain Enter, so the remote could not tell them apart; it
  now emits the escape+return sequence that means "newline, do not submit"
  (the same bytes Alt+Enter already produced).

- **Clicking an OS notification brings ssh-tool to the foreground.** A
  clicked update or prompt notification (host-key, MCP approval, remote
  browser, share join) now raises and focuses the window - un-hiding it from
  the tray and un-minimising it if needed - so the thing the notification is
  about is actually on screen. The update notification additionally opens the
  update dialog straight away. Previously the toast was inert and the app
  stayed in the background.

- **Reopen-last-session restores a saved local-shell connection correctly.**
  A saved local connection (one that runs an initial command, e.g. a
  "claude" launcher) used to come back on restart as a bare default shell,
  losing its command. It now reconnects through the saved connection so its
  initial command runs again. An ad-hoc local shell whose auto-resolved kind
  the spawner could not accept back (Linux/macOS "shell") also no longer
  fails the restore with an "unsupported shell kind" toast.

- **No more console noise from the server-stats readout on local shells.**
  The optional status-bar server-stats probe was firing against local PTY
  sessions, which have no SSH server to query, producing a rejected request
  every few seconds. It now runs only for SSH sessions.

---

## [0.72.1] - Batch exec shares the bastion; broadcast focus; Connect-all guard

### Fixed

- **"Run command" (batch exec) now reuses one connection to a shared jump
  host**, the same way bulk connect does. Running a command across many
  hosts behind one bastion used to open a separate connection to the
  bastion per host - the same simultaneous-handshake problem that made
  bulk connect trip a bastion's rate limit. It now dials the bastion once
  and runs each host's command through a channel on it.

- **Closing the broadcast panel returns keyboard focus to the terminal**,
  so you can keep typing without clicking first (matching the snippet and
  system-status popups).

- **"Connect all" from the multi-select panel now honours the same guards
  as everywhere else** - the "connecting to N in the background" message,
  the confirmation past five hosts, shared-bastion reuse and the connect
  stagger. This entry point had its own parallel-connect path that skipped
  all of that.

---

## [0.72.0] - Faster bulk connect: shared bastion, host-key accept-all

### Added

- **Shared bastion connections for bulk connect.** Connecting to many
  hosts that all sit behind the same jump host now opens ONE connection to
  that bastion and rides a channel per target through it, instead of one
  full SSH connection to the bastion per target. Previously a Connect-all
  onto a dozen hosts behind one bastion fired a dozen simultaneous
  handshakes at it, tripping the bastion's connection-rate limit
  (`MaxStartups`) so some failed with "handshake failed: EOF" and the
  batch stalled for ~10s on retries. Now the same batch comes up in a few
  seconds with no failures. The shared connection is reused across
  connections that resolve to the same jump prefix (whether they inherit
  it from a common folder or configure it independently), and it is torn
  down a few seconds after its last session closes.

- **"Trust & remember all" for unknown host keys.** When a bulk connect
  hits several hosts whose keys you have not seen before, the host-key
  prompt now offers a single button to trust and remember every queued
  UNKNOWN host at once, instead of clicking through each. A CHANGED host
  key (a possible man-in-the-middle) is never bulk-accepted - each still
  requires individual review.

- **Bulk-connect feedback.** Starting a multi-host connect shows a brief
  "Connecting to N connections in the background" message so it is clear
  the connects are running, and connecting to more than five hosts at once
  asks for confirmation first so a stray Enter on a whole folder does not
  silently open dozens of sessions.

### Changed

- Bulk connects are throttled to a few concurrent handshakes with a small
  stagger, as defence-in-depth for batches that span several different
  bastions (the shared-bastion work removes the pressure on any single
  one).

### Fixed

- **VNC over a network profile no longer drops every two minutes.** A VNC
  console reached through a userspace WireGuard profile did not hold the
  tunnel open, so the profile's idle-stop tore the tunnel down mid-session
  and the console had to re-establish it on the next frame (a visible
  ~2-minute stall/reconnect cycle). The console now holds the tunnel up
  for its whole lifetime and releases it on close, exactly like an SSH
  session does.

---

## [0.71.1] - Share-to-browser and VNC-over-WireGuard fixes

### Fixed

- **Share to browser now honours the interface you pick.** Switching off the
  default network interface (on Windows the WSL/Hyper-V vEthernet often sorted
  first) had no effect: the guest URL still came out on the old address because
  the server reused its existing listener instead of rebinding. It now rebinds
  to the chosen interface when no share is currently active (a live share on the
  old address blocks the move, with a clear error, so guests are never cut off).
  The interface picker also sorts real LAN adapters ahead of host-only virtual
  ones (Hyper-V / WSL vEthernet, VMware, VirtualBox, docker), so the default
  selection lands on an address a guest on your network can actually reach.
  Overlay adapters (WireGuard, Tailscale, ZeroTier) stay selectable as before.

- **VNC over a network profile (userspace WireGuard) now connects.** A direct
  VNC dial ignored the connection's network profile and used the OS routing
  table, which has no route to a userspace WireGuard tunnel - so a VNC host
  reachable only over the tunnel came back "unreachable" even with the profile
  forced to always-on. The direct dial now goes through the tunnel, matching the
  first SSH hop.

- **VNC through a jump host over a network profile no longer times out.** The
  VNC jump path did not normalise its connect timeout, so the first-hop dial
  through the tunnel was built with an already-expired deadline and failed
  instantly (a jump with no network profile worked, one with a profile timed
  out). The jump chain now applies the same default connect timeout as a normal
  SSH connect.

---

## [0.71.0] - System status popup, export/import + local-shell fixes

### Added

- **System status popup.** Click the server-status readout in the status bar
  (load / memory / disk / users) for a full "at a glance" view of the focused
  session's remote host: CPU load against core count, memory and swap, every
  real filesystem with used / total / free, plus uptime, kernel, and the
  logged-in users by name. Pseudo and temporary mounts (tmpfs, overlay,
  loop-mounted snaps, the EFI partition, /run and the kernel virtual
  filesystems) are hidden so only disks you care about show. Bars are colour
  coded per metric - a disk at 80% and any real swap use turn amber, and each
  goes red at its own critical point. A refresh button re-probes on demand; it
  uses the same read-only side channel as the status-bar readout, so nothing
  new runs on the host. Closing the popup hands keyboard focus back to the
  terminal. The readout (and popup) stay gated behind the existing optional
  server-status setting.

### Fixed

- **Export now carries built-in icons.** Exporting a folder or the whole app
  dropped the built-in (named) icons and their colours on connections, folders,
  credentials, and credential folders; they now round-trip. A new "local-shell
  connections" option in the export dialog (on by default) leaves machine-local
  terminals out of a shared export, and the strip wording is clearer about what
  each tick removes.
- **Importing a connection with a missing credential no longer leaves a dangling
  reference.** If the referenced credential was not in the archive, the import
  kept its original id - a phantom UUID you had to find and replace by hand. It
  now falls back to inherit (so the folder default applies) and warns about any
  references it dropped.
- **Duplicate tab works for every session type.** Right-click - Duplicate tab
  silently did nothing for local shells, ad-hoc local terminals, and dynamic
  panes (it always tried an SSH dial); it now re-opens the right kind of session.
- **Local-shell panes regained the broadcast and scrollback-search buttons**
  that were stripped along with the SSH-only toolbar.
- **VNC "connecting" overlay is readable on the Latte theme.** The text used an
  undefined colour token and inherited a dark colour on the dark scrim; it is
  now pinned to a light colour that reads on every theme.
- **Per-connection "Open VNC on connect".** A host you only ever reach over VNC
  (a Windows box) can now open its VNC console on double-click instead of an SSH
  terminal - a checkbox next to the VNC console toggle. Batch-connect and the
  explicit SSH actions still open a terminal.

---

## [0.70.0] - Local-shell connections, more icons, close + theme fixes

### Added

- **Local-shell connections.** A connection can now be a saved local terminal
  instead of an SSH host: pick a shell (or Auto) and a command it runs on open.
  Use it for a telnet client to a console server (`telnet 10.0.0.5`), a serial
  console (`screen /dev/ttyUSB0`), a REPL, `docker exec`, or Claude Code on a
  double-click (`claude`). It lives in the tree like any connection - name, tags,
  icon, favourite, folder inheritance for the command - and opens with a
  double-click. Exiting the shell (`exit` / Ctrl-D, or the command finishing)
  closes the tab. Create one from the new local-shell button in the tree toolbar,
  the right-click menu, or "New local shell here…" under a folder. The editor
  hides everything SSH-only (host, port, credential, jump host, VNC, forwards).
- **More built-in icons.** Added device / OS / role icons: phone, laptop, NAS,
  Apple, printer, camera / NVR, a robot (Claude Code) and sparkles, a console
  server and a serial plug, and a lightbulb - alongside the existing set.

### Changed

- **New folder / connection / local shell from the toolbar now lands in context.**
  With a folder selected they're created inside it; with a connection selected
  they're created alongside it in the same folder; with nothing selected, at the
  root. No more creating at the root and dragging into place.
- **The connection header icon matches the tree.** The editor header showed a
  fixed server glyph even when the connection had its own icon; it now renders the
  connection's actual icon (uploaded image, built-in icon, or the default),
  consistent with the tree row.

### Fixed

- **Closing the last terminal tab no longer leaves a blank window.** Closing the
  final tab from the tab-bar "✕" (or a VNC tab) could leave the app on an empty
  white screen instead of returning to Connections. It now reliably bounces back
  to the connections view whenever the last tab closes, regardless of how it was
  closed.
- **Local terminals now close on exit.** A local shell (WSL / cmd / PowerShell /
  bash) that you exited with `exit` or Ctrl-D left the tab hanging with a dead,
  blinking cursor - the shell had ended but the tab never noticed. It now closes
  (or shows a disconnected state) exactly like an SSH session.
- **No more dark-theme flash on launch when using the light (Latte) theme.** The
  window painted the default dark theme for a frame before switching to your saved
  theme; the theme is now applied before the first paint.

---

## [0.69.0] - Built-in icons, UI polish, consistent cross-platform glyphs

### Added

- **Built-in icons with a colour, for connections, folders, credentials, and
  credential folders.** Pick from a curated set (server, database, container,
  cloud, router, shield, terminal, and more) and tint it with any of the eight
  palette colours - no need to hunt down and upload an image. Set it from the
  editor; the icon shows in the tree and next to the connection name in its
  terminal tab. Uploaded images still work and take priority; choosing one clears
  the other.
- **VNC quick-launch in the connection header.** Connections with VNC enabled get
  a VNC button next to Connect, so you can open the console without the right-click
  menu.
- **First-run vault explainer.** The "set master passphrase" screen has an
  expandable "(i) What is this, and why?" section covering what the vault protects,
  how the encryption works, when you're asked for the passphrase, and why there is
  no reset.

### Changed

- **Icons are consistent across Windows, macOS, Android, and Linux.** Interface
  glyphs that used to be plain text/emoji characters (the info marker, favourite
  stars, and every right-click menu icon) are now drawn from the icon set, so they
  look the same everywhere instead of relying on each platform's emoji rendering.
- **Larger, easier-to-read folder expand/collapse arrows** in both the connection
  and credential trees.
- **Settings checkboxes all look the same now.** A few toggles rendered
  differently - one had its checkbox centered, another had no card border - while
  most sit in a bordered "card". Every checkbox is now a card matching the radio
  option cards, including the same accent highlight when selected.

### Fixed

- **The window reopens on the monitor it was closed on (multi-display setups).**
  On Windows the display list can enumerate late during startup, so a window that
  was on a secondary monitor was judged "off-screen" and recentered onto the
  primary. The saved position is now restored verbatim, and the off-screen safety
  check that recenters an unreachable window is deferred until the display list is
  reliable - so a genuinely off-screen window is still rescued, but a window on a
  second monitor is left where it belongs.

---

## [0.68.2] - Fix Bitwarden "no such column" error on older profiles

### Fixed

- **Bitwarden settings no longer fail with "no such column: network_profile_id".**
  A DB created before the WireGuard-routing feature was missing that column, and
  the schema change that added it only applied to brand-new databases. A repair
  migration now adds the column to existing databases, so listing and editing
  Bitwarden servers works again.

---

## [0.68.1] - Update check ignores helper releases

### Fixed

- **The update check no longer offers a "helper-v1" build as an app update.** It
  used GitHub's "latest release" endpoint, which flags whichever release was
  published most recently - so re-publishing a sidecar-helper release (helpers
  ship on a separate tag namespace) made the app report the helper as the latest
  version. The check now lists releases and picks the newest actual app version,
  ignoring helper tags entirely.

---

## [0.68.0] - Settings reorg: External secrets, Network group, tidier nav

### Changed

- **KeePass, Bitwarden, and Infisical now share one "External secrets" section.**
  Instead of three separate side-nav rows, there is a single entry with a tab
  picker inside - the sidebar stays short as more backends are added. Ctrl-K still
  finds each one directly (`keepass`, `bitwarden`, `infisical`) and jumps straight
  to its tab.
- **Network profiles moved out of Appearance into its own "Network" group.** VPN /
  WireGuard / NetBird / Tailscale profiles were filed under Appearance, which never
  made sense; they now sit in a dedicated group.
- **Updates folded into Diagnostics.** The one-item "App" group is gone; Updates
  sits alongside Logs and About.

---

## [0.67.2] - Palette jumps to Settings, network-profile kind fix

### Added

- **The Ctrl-K command palette now finds Settings sections.** Type `bitwarden`,
  `wireguard`, `terminal`, `backup` (etc.) and a "Settings: <section>" row takes
  you straight there - no more hunting down the side-nav. Every section is
  reachable, and each carries extra search terms (e.g. `2fa` and `vaultwarden`
  find Bitwarden, `vpn` finds Network profiles, `mcp` and `yolo` find LLM access).

### Fixed

- **Toggling a NetBird or Tailscale profile's connect policy no longer turns it
  into a WireGuard profile.** Switching always/auto or pausing a profile rewrote
  its stored config through a WireGuard-shaped serializer that dropped the profile
  kind and the provider fields (management URL, device name, control URL, ...), so
  the profile silently degraded into a broken WireGuard one. The policy toggle now
  patches only the mode/paused fields and leaves everything else intact. Profiles
  already damaged by an earlier version must be re-created; this stops it happening
  again.

---

## [0.67.1] - Grouped credential kinds, subtitles in searchable pickers

### Changed

- **The "New credential" kind list groups the external secret managers.** KeePass,
  Bitwarden, and Infisical now sit under an "External secret managers" heading in
  the dropdown instead of being loose among the built-in kinds.
- **Searchable pickers show the folder / collection / environment as a subtitle.**
  When you pick a KeePass entry, Bitwarden item, or Infisical secret, each row now
  shows its group on the right, so two entries with the same name are easy to tell
  apart. The group text is searchable too.

---

## [0.67.0] - Initial command on connect, searchable pickers, full update notes

### Added

- **Run a command automatically on connect.** Connections and folders gain an
  **Initial command** setting - `cd /var/www`, `tmux new -A -s main`,
  `source venv/bin/activate`, etc. Set it on a folder and every connection under
  it lands the same way; a connection can override it or opt out. It runs on the
  target host only and appears in your scrollback like anything you'd type.
- **Searchable secret pickers.** When creating a credential from KeePass,
  Bitwarden, or Infisical, the entry/item/secret dropdown is now a search box, so
  picking one out of many is a type, not a scroll.

### Changed

- **The update dialog shows every version's changelog**, not just the newest.
  Since the updater jumps you straight to the latest release, the notes now list
  each version between the one you're on and the latest, newest first.

## [0.66.0] - PuTTY .ppk keys + SuperPuTTY import

### Added

- **Import PuTTY `.ppk` private keys directly.** The key importer now accepts a
  PuTTY `.ppk` (v2 or v3) as well as OpenSSH/PEM - paste it into the private-key
  box, or use **Browse .ppk** on the file-reference kind. It is converted to
  OpenSSH and stored in the vault (an encrypted `.ppk` asks for its passphrase);
  no manual `puttygen` step.
- **SuperPuTTY session import.** Load a SuperPuTTY `Sessions.xml`
  (Settings -> Import -> SuperPuTTY) to bring your SSH sessions and their folder
  tree across. Non-SSH protocols are skipped; SuperPuTTY stores no passwords, so
  attach credentials afterwards.

## [0.65.0] - LLM auto-run (YOLO) mode + in-app system prompt

### Added

- **Auto-run ("YOLO") share level for LLM sessions.** Alongside *Read only* and
  *Read + run*, you can now share a session so the LLM's commands run **without a
  per-command approval prompt** - for hands-off work. It is an explicit,
  per-session opt-in (never a default) and the share button turns red so it's
  obvious. A built-in safety net still forces a prompt for genuinely
  catastrophic commands - recursive delete of a system path, disk wipe,
  shutdown, fork bomb, and the like - which auto-run can't bypass. Every command
  is recorded either way.
- **Copy the LLM system prompt from inside the app.** A **Copy system prompt**
  button in Settings -> LLM and in the Share-with-LLM popover puts the ssh-tool
  system prompt on your clipboard, ready to paste into Claude Code's `CLAUDE.md`
  or your MCP client's system-prompt field. The prompt now also tells the model
  to be extra careful in auto-run mode.

## [0.64.0] - Update notifications and a stale-download fix

### Added

- **A new version now raises an OS notification.** When the periodic update
  check finds a newer release, ssh-tool posts a system notification (in
  addition to the in-app pill), so you learn about it even with the window in
  the background. It fires at most once per version, and respects the
  notifications toggle.

### Fixed

- **The updater no longer downloads a stale version.** If a newer release
  shipped between an update check and clicking download, ssh-tool used to
  download the version from the earlier check, then prompt again after
  restart - a loop. It now re-checks for the newest release at download time
  and pulls that one.

## [0.63.0] - Infisical secret backend

### Added

- **Read SSH secrets straight out of an Infisical server at connect time.**
  Infisical joins KeePass and Bitwarden as a live credential backend: pick a
  secret from a project/environment and a connection resolves its value from
  the server every time it connects - nothing is copied into the local vault.
  Register a server under Settings - Infisical (name, URL, and a machine-
  identity API key you can create inline), then use "From Infisical" on any
  connection's credential row, or create a "From Infisical server" credential
  directly. The picker browses your projects, environments and secrets
  (nested folders included), with search.
- Infisical is the simplest backend of the three: it decrypts server-side, so
  there is no master password and no vault sync - just the API key. Each
  secret is read fresh on connect; if the server is briefly unreachable the
  last value seen is used so an in-flight connect keeps working. The access
  token is held only in memory and dropped when the vault locks.
- A server can be reached through a WireGuard network profile when it is only
  available over the tunnel. "Test login" verifies the API key from Settings.
- Copy password / username works for Infisical-backed connections, same as
  the other backends.

## [0.62.2] - Copy password / username for KeePass & Bitwarden

### Fixed

- **The connection "copy password" and "copy username" buttons now work
  for KeePass- and Bitwarden-backed credentials.** Copy password
  previously failed with a "no vault secret" error because these
  credentials keep no secret in the local vault - the value is read live
  from the .kdbx / server. It is now resolved the same way a connection
  resolves it, and copy username falls back to the entry's stored
  username.

## [0.62.1] - Auth prompt fixes

### Fixed

- **The authentication prompt now focuses its first field on open**, so you
  can type the password / verification code straight away without clicking
  into the box first.
- **ssh-tool now presents an OpenSSH-style client version string.** The
  underlying library's default ("SSH-2.0-Go") is treated as a non-standard
  client by some servers and SSH-aware middleboxes, which could drop the
  connection right after authentication; the connection now identifies as a
  normal OpenSSH-family client.

## [0.62.0] - Persistent browser profile option

### Added

- **Keep a persistent browser profile for the SOCKS launcher.** Settings ->
  Browser launcher has a new "Use a persistent browser profile" toggle. Off
  (default) opens a fresh isolated profile each time, as before. On, the
  launcher reuses a dedicated profile so logins and cookies survive between
  launches - handy when a tunnelled site needs your saved credentials. It is
  still a dedicated profile, kept separate from your everyday browser, so the
  proxy applies reliably and normal browsing isn't tunnelled. Works with both
  Chromium- and Firefox-family browsers (on WSL a persistent Firefox profile
  falls back to isolated).

## [0.61.0] - Interactive username and password / 2FA prompts

### Added

- **Prompt for a username at connect time.** A connection can now be left
  without a username - instead of failing, ssh-tool asks for one when you
  connect. Handy when the same key authenticates several accounts on a
  server and you pick which to log in as each time.
- **Password and 2FA prompts when the server asks.** If a stored key is
  rejected, or the server requires a typed password and/or a verification
  code (keyboard-interactive / PAM 2FA), ssh-tool now shows a prompt and
  passes your answers through, instead of the connection dying. Your
  configured auth (key, saved password, opkssh) is still tried first - the
  prompt only appears when that isn't enough or the server demands it. A
  connection with no credential at all is fully promptable: username, then
  the server's password / code challenge.

  Prompts apply to the connection's target host; jump hosts still use their
  configured credentials. The prompt window flashes the taskbar and pops an
  OS notification when ssh-tool isn't focused.

## [0.60.0] - Read secrets straight out of Vaultwarden / Bitwarden

### Added

- **Vaultwarden / Bitwarden as a live credential backend.** Point
  ssh-tool at a self-hosted Vaultwarden (or Bitwarden) server and
  reference its items directly, **organizations and collections
  included**: the password or SSH key is decrypted from the server's
  vault at connect time and never copied into ssh-tool's own store. The
  server stays the source of truth - it is read-only, never written to.

  - **Register servers in Settings -> Bitwarden.** Sign-in uses an API
    key (Settings -> Security -> Keys on your server), picked from your
    credentials with an inline "Create" button so you can add one without
    leaving the form. The master password is sealed in this app's vault
    and used only to decrypt the fetched vault - it is write-only (never
    shown again) and never leaves your machine.
  - **Reference an item straight from the connection.** Next to the
    Credential picker on any connection or folder there's a "From
    Bitwarden" button (shown once you have a server registered): it opens
    the vault as a searchable Organization -> Collection -> Item tree, and
    picking an item creates and assigns a credential for it in one step.
    Password, username, custom fields, and native SSH-key items are all
    resolvable; picking the same item again reuses the existing credential.
  - **Behind a VPN.** A server reachable only over the tunnel can be
    dialed through a WireGuard network profile (chosen per server in the
    settings form), the same way an SSH first hop is.
  - **Fresh when it matters, resilient when offline.** Items are synced on
    unlock and re-checked when a cached copy is older than a few minutes,
    so a teammate's just-added org item shows up without a restart; a Sync
    button forces a pull. If the server is unreachable, a still-open or
    on-disk cache is used (marked stale) rather than breaking a connect.
    The cache is sealed with your vault and worthless without it. Locking
    the vault drops every decrypted server from memory.

## [0.59.0] - Read secrets straight out of KeePass

### Added

- **KeePass as a live credential backend.** Point ssh-tool at a KeePass
  `.kdbx` file and reference its entries directly: the password (or
  private key) is read out of KeePass at connect time and never copied
  into ssh-tool's own store. KeePass stays the source of truth - the
  file is opened read-only and never written to.

  - **Register databases in Settings -> KeePass.** Local file (with a
    native Browse button so you don't type the path by hand), or remote
    over WebDAV / SFTP. The database's master password (and optional key
    file) are sealed in this app's vault, so unlocking ssh-tool once
    opens KeePass too - no second prompt per connection.
  - **Reference an entry straight from the connection.** Next to the
    Credential picker on any connection or folder there's a "From
    KeePass" button (shown only once you have a database registered): it
    opens the database as a searchable group tree, and picking an entry
    creates (and assigns) a credential for it in one step - no need to
    hand-build a credential first. Picking the same entry again reuses
    it. Auto-created KeePass credentials collect under a "KeePass"
    credential folder and show a database icon (labelled "keepass") so
    they're easy to tell apart from vault passwords. The credential
    editor's "From KeePass database" kind does the same thing when you
    want to create one up front. You choose the entry's password, a
    custom field, or an attachment (for a private key stored as a file
    inside KeePass); entries are referenced by their stable UUID, so
    renaming or moving them in KeePass doesn't break the link.
  - **Remote databases stay fresh, safely.** A remote `.kdbx` is fetched
    when you unlock and again whenever the cached copy is more than a few
    minutes old, using a conditional request so an unchanged file isn't
    re-downloaded. If the remote is unreachable the last cached copy is
    used and you're told it's stale rather than silently authenticating
    with old data. A Refresh button (in Settings and in the entry picker)
    forces a pull after you've just added an entry in KeePass. The cached
    file is stored encrypted - it's the original KeePass blob, worthless
    without the vault-held master.
  - Decrypted databases live in memory only and are wiped the moment the
    vault locks, exactly like the vault's own secrets. opkssh is
    unaffected - it keeps its own vault-backed lifecycle.

---

## [0.58.0] - Share a live session to a web browser

### Added

- **Share a live SSH (or local) session to a plain web browser.** Turn
  it on in Settings -> Sharing, then right-click a tab and choose
  "Share to browser". A colleague opens the link in any browser - no
  ssh-tool needed on their side - and watches your terminal live.
  Read-only by default, or full control, where the guest types into the
  same terminal as you (tmux-style).

  - **You approve every guest.** When someone opens the link you get a
    prompt showing their IP and a short word-code (like
    "cobalt-otter-viola-medley"); you confirm that code with them
    out-of-band, so a leaked link is worthless without your approval.
  - **You pick which tabs to share and which network interface to serve
    on**, and whether the guest sees the existing scrollback or only new
    output. A full-control guest is shown loudly - a red banner and a
    tab marker - and can be kicked, or all sharing stopped, in one click
    from the status bar.
  - **Live layout.** Splitting a shared tab, adding a tab to a share, and
    switching tabs all follow through to the guest; the guest can follow
    your active tab or look around on their own.

  The connection is encrypted (a self-signed certificate whose
  fingerprint is the word-code you compare). Both machines must be able
  to reach each other - use it on a LAN or over an existing VPN /
  WireGuard profile; there's no cloud relay. If the chosen port (8443 by
  default) is already in use, the share falls back to a free one.

- Also fixed a long-standing bug where breaking a split into separate
  tabs (ungroup, or popping a pane out) named the new tabs with a raw
  session id instead of the connection name.

- **Dragging the window between monitors with different scaling** (say a
  125% laptop screen and a 100% external) no longer leaves the interface
  rendered tiny at the old scale (Wails runtime bump).

### Known issues

- Grouping two already-shared tabs and then ungrouping them drops the
  second tab from the share; re-add it with "Add to share". A share of a
  single tab, splitting/ungrouping a single shared tab, and adding tabs
  all work correctly.

---

## [0.57.0] - Sending batch results to someone

### Added

- **"Copy all" in the batch command runner.** Running a command across
  a dozen hosts is easy; handing the result to a colleague was not.
  Dragging a selection across the results picked up the output but
  dropped the host names, so what you pasted was a wall of text with
  nothing saying which host each part came from.

  The button copies everything with each host named, and pastes into
  Teams, Slack or Outlook as a heading per host with its output in a
  real code block. An editor or a shell gets the same content as plain
  text. Healthy hosts are just name and output - the exit code and the
  timing are noise to whoever you are sending this to. A host that timed
  out or exited non-zero says so, because there the absence of output is
  the whole point.

  Dragging a selection still works and now picks up the host names too;
  that path stays raw (timings and exit codes included) for when you
  want exactly what is on screen.

- **Ctrl+C copies a selection in Windows copy/paste mode**, the way
  Windows Terminal and PuTTY do, and clears the selection as it goes -
  so the next Ctrl+C interrupts as usual. With nothing selected it is
  SIGINT, unchanged. Linux and macOS modes are untouched: selecting
  already copies in Linux mode, so Ctrl+C stays an interrupt there.

- **Selecting text in Linux mode now confirms the copy** with a toast.
  It was already copying silently, which left you guessing.

---

## [0.56.0] - Dead sessions get noticed; recording asks first

### Fixed

- **A session whose chain died silently now gets noticed.** Behind a
  jump host, a session could hang forever with the tab still green:
  keystrokes went nowhere, no output ever came, and the only way out
  was closing the tab by hand.

  Nothing below the SSH layer can see this happen. The TCP socket
  your machine owns goes to the JUMP, and the far hop rides inside it
  as an SSH channel - so when a firewall or VPN on the jump's far side
  drops that flow without notice, your socket stays perfectly healthy.
  The jump is still up; the kernel is right. Only a probe travelling
  the whole chain and back can tell that the far end has stopped
  answering.

  That probe now always runs. Keepalive set to 0 means "send no
  keepalive traffic", not "never notice that the link is gone", so a
  session with no keepalive configured still gets a slow
  detection-only probe (once a minute). Probes also gained a deadline
  - previously one could block forever on a dead chain, which is why
  even a configured keepalive prevented drops without ever detecting
  one. When a probe goes unanswered the session now disconnects the
  normal way: the tab turns red, and auto-reconnect kicks in if you
  have it on.

- **Launching ssh-tool while it is already running raises the existing
  window** instead of quietly starting a second copy of the whole
  application. Two instances each opened the database and each held
  their own picture of your connection tree, which meant one could
  overwrite an edit you had just made in the other, with no error
  anywhere.

### Added

- **Recording asks before it starts.** A recording writes everything
  the session prints to a plaintext file - a config you `cat`, a token
  a command echoes back - so it no longer begins on a single
  unconfirmed click. The prompt names the destination folder and can
  be turned off ("Ask before starting a recording") if you record
  routinely.

- **Session recording is its own settings section** (under Security),
  instead of being buried at the bottom of the Terminal page. It
  decides whether the contents of your sessions land on disk
  unencrypted, which is where it belongs.

---

## [0.55.2] - Numeric fields could not be saved

### Fixed

- **Keepalive was impossible to set.** Typing a value into the
  keepalive field (on a connection or a folder) lit up the Save
  button, but clicking it did nothing at all - no error, no toast,
  nothing saved. The same silent dead-end hit the VNC port field,
  the keepalive and port fields in the batch editor (Apply did
  nothing), and the "add port override" button in the tcpdump
  capture dialog.

  All of these are `<input type="number">` fields whose backing
  variable is declared as a string. Svelte hands back a number for
  a numeric input as soon as the user types, so the save handler's
  `.trim()` call threw before it ever reached the backend, and the
  exception was swallowed. The dirty check compared the same number
  against a string, which is why Save lit up but nothing else
  happened. The numeric fields are now normalised before use.

---

## [0.55.1] - Android build fix

### Fixed

- **Android build.** The v0.55.0 auto-unlock strength warning added a
  `SidecarStrength` helper to the desktop machine layer but not to the
  Android stub (auto-unlock is disabled there), breaking the Android
  compile. Added the parity stub (always reports "none"). Desktop
  unaffected.

---

## [0.55.0] - Security hardening

A pass over the newer network- and LLM-facing surfaces. No behaviour you
rely on day to day changes; the defaults just got safer.

### Changed

- **Give internet now only reaches the public internet by default.** The
  reverse proxy dials out from this machine's network, so previously a
  process on the borrowing server could ask it to reach your own localhost
  or private LAN. It now refuses internal / private / loopback / link-local
  targets (including cloud-metadata `169.254.169.254`) unless you tick the
  new **Allow reaching my local/private network** box in the tunnels
  popover. Names are resolved on this side, so a hostname pointing at an
  internal IP is caught too.
- **The LLM activity log no longer stores command output by default.**
  Output could contain secrets the LLM read (a `.env` file, environment
  variables, kubernetes secrets), and the audit log is a plaintext file on
  disk. The command, gate decision, and exit status - the actual audit
  trail - are still recorded. A new **Also store command output in the
  audit log** toggle (under the audit setting) re-enables full capture if
  you want it.
- **The local MCP bridge socket now requires a token too.** The
  cross-boundary TCP leg already did; the primary socket now matches it, so
  an unrelated local process that finds the socket can no longer attach and
  read shared-session scrollback. The bridge subprocess reads the token
  from a `0600` file, same as before - no setup change.

### Fixed

- **The LLM can now see dynamic-inventory hosts.** `list_connections` (the
  MCP bridge search) only returned saved connections, so hosts pulled from a
  Proxmox / Hetzner / cloud dynamic folder were invisible to a connected LLM.
  They now appear (marked "dynamic") and `connect` can open them.

### Added

- **Auto-unlock strength warning.** On platforms where the machine-bound
  auto-unlock uses the older format (macOS, or a container with no
  `/etc/machine-id`), the Vault settings page now says so - its key can
  fall back to the hostname, which is weaker binding. Your passphrase and
  the encrypted vault are unaffected; this only concerns the convenience
  auto-unlock.

---

## [0.54.0] - Multi-window tab moves, split/detach fixes

### Added

- **Send a tab to another window.** Right-click a tab and pick
  **Send to <window>** to move it to any other open window - useful for
  pushing a terminal onto a second monitor without opening a new window.
  (A native drag can't cross window boundaries in a WebView, so this is a
  menu action.) The session stays live; works between the main window and
  detached windows in any direction.
- **Move a single pane to its own tab.** A split pane's toolbar now has a
  button to pop just that one pane out into its own tab, leaving the rest of
  the split intact (unlike "Ungroup tabs", which splits every pane out).

### Fixed

- **Detaching a tab no longer spills query-response garbage into the remote
  shell.** Rebuilding the terminal on detach replayed the scrollback, which
  could make xterm re-answer terminal queries (colour / device-attributes) in
  the replayed history and send those answers to the shell as junk like
  `2RR0;276;0c10;rgb:...`. Those responses are now suppressed during replay.
- **Redocking a detached window brings back all its tabs.** Previously only
  the first tab returned and the rest were lost with their sessions left live
  in the background (visible in the counter and as green in the tree, but
  unreachable).
- **The connection detail header stays visible while the form scrolls** - the
  name, Save, Connect, Use-different-credential and Delete actions no longer
  scroll out of reach on a long form.
- **Connect failures also raise a toast**, so a failed connection is visible
  even when you've scrolled the form down past the top-of-form error banner.

## [0.53.0] - LLM activity log, notifications, and MCP polish

### Added

- **LLM activity log.** Everything a shared LLM does - run, type, connect,
  read - is now recorded and visible in an **LLM activity** panel: the
  command, whether it auto-ran or needed your approval, the exit status, and
  (for runs) the captured output, expandable per row. Open it from the robot
  icon in the status bar (all sessions) or from a session's Share-with-LLM
  popover (that session). It reads newest-at-bottom like a terminal and
  auto-scrolls. A toggle under LLM settings also keeps a durable copy in the
  audit log so it survives restarts.
- **Desktop notifications + taskbar flash for prompts that need you.** When
  the app is in the background and something blocks on you - an LLM approval
  request or a host-key confirmation - ssh-tool now flashes the taskbar and
  pops an OS notification with the actual ask ("An LLM wants to run a command
  on <host>"), so a prompt you're waiting on from your LLM client in another
  window doesn't sit unseen. The notification is opt-out (on by default) under
  LLM settings; the flash clears when you focus the window or answer.
- **System-prompt doc for LLM clients.** `docs/MCP_SYSTEM_PROMPT.md` is a
  ready-to-paste system prompt that teaches an LLM client how to use the
  ssh-tool tools well and safely (start with list_sessions, treat terminal
  output as untrusted, respect approvals). Drop it in your CLAUDE.md (Claude
  Code) or the system prompt (LM Studio).

### Fixed

- **A session the LLM opened via connect now shows a terminal tab.** Previously
  a headless connect from the MCP bridge left the session live but without a
  visible tab; it now appears and switches into view.
- The status-bar robot icon only shows when a session is actually shared with
  an LLM (it was showing whenever the bridge was enabled).
- The LM Studio `mcp.json` snippet now escapes the Windows binary path so it's
  valid JSON.

## [0.52.0] - Give internet + share a session with an LLM

### Added

- **"Give internet" - one-click reverse proxy for a server with no
  outbound net.** Open the tunnels popover on a connected session and
  click **Give internet**: ssh-tool raises a reverse tunnel on the
  server (loopback `127.0.0.1:3182` by default, overridable) and serves
  the proxying itself - no squid, no external tooling. It shows a ready
  to paste `export http_proxy=...` block; run that on the server and its
  HTTP/HTTPS traffic (apt, curl, wget, pip, dnf) flows out through your
  machine. DNS is resolved on the ssh-tool side, so the server does not
  need a working resolver for proxied traffic. The running proxy appears
  in the popover with live byte counters and a Stop button, and tears
  down automatically when the session disconnects.

- **Share a live session with an LLM (MCP bridge).** You can now attach
  an external LLM client (Claude Code, etc.) to a running SSH session so
  it can help you debug - read what's on screen, pull logs, propose and
  run commands. It's off by default: enable it under
  **Settings -> LLM (MCP) access**, register ssh-tool once with your LLM
  client, then share a specific session with the **Share with LLM**
  button in the pane toolbar (read-only or read+run). The registration command
  is shown for Claude Code and as an `mcp.json` block for LM Studio (any
  MCP client works the same way). The bridge is local-only (a unix
  socket on Linux/macOS, a loopback pipe on Windows) - nothing is
  exposed to the network, and no session is reachable until you share
  it. Read-only commands run on their own; anything that could change
  state pops an approval prompt where you Run it, type it into your
  terminal without pressing Enter, or Deny. The LLM can also **search
  your saved connections and open one** (by name/folder only - hostnames
  aren't exposed until a connect, which you approve, and the new session
  is then shared automatically). A shared session shows a badge on its
  tab so you always know what the LLM can see. If your LLM client runs
  in WSL while ssh-tool runs on Windows, enable the optional
  token-guarded loopback-TCP listener. Terminal output handed to the LLM
  is treated as untrusted data, never as instructions. Grants are
  cleared when the session disconnects. Desktop only.

## [0.51.0] - Credential expiry + dark dropdowns on Linux

### Added

- **Credential expiry dates.** API tokens, setup keys and auth keys are
  usually time-limited - you can now set an **Expires** date on a
  credential (API token, password, or SSH key) when you create or edit
  it. The credential list shows an amber "expires in Nd" badge when one
  is within two weeks of lapsing and a red "expired" badge once it has,
  so a dead token is visible at a glance instead of surfacing as a
  mystery auth failure. Leave the date blank for no expiry.

### Fixed

- **Native dropdowns rendered white on the dark theme (Linux).** The
  `<select>` popup lists (credential kind, conflict mode, ...) drew
  white-on-white under WebKitGTK because the engine wasn't told the UI
  is dark. They now follow the theme. Windows was unaffected.

## [0.50.0] - Tailscale + helpers on their own release track

### Added

- **Tailscale network profiles.** Tailscale joins WireGuard and NetBird
  as a userspace tunnel kind: route a connection's first SSH hop through
  your tailnet with no TUN adapter and no admin. Like NetBird it runs as
  an optional one-click plugin and each machine registers as its own
  node, so a synced profile is safe across machines. A profile takes a
  control URL (blank for Tailscale's own, set for self-hosted
  Headscale), a hostname (pre-filled from the machine name), and a
  reusable `tskey-auth-` key stored as a credential. Desktop only (the
  helper is a separate process Android can't spawn). See the guide's
  Network-profiles section.

### Changed

- **VPN helpers now update on their own schedule.** The NetBird (and new
  Tailscale) sidecar helpers ship on a separate release track, decoupled
  from the app version, so a helper can be patched without an app update
  and updating the app no longer forces a helper re-download unless the
  underlying protocol actually changed. The helper and app negotiate a
  protocol version on start; a mismatch now reports a clear "update the
  helper" / "update ssh-tool" message instead of failing obscurely.
  First upgrade from 0.49.0 re-downloads the helper once (it predates
  the versioned protocol), then stays decoupled.

## [0.49.0] - Remote-disconnect for synced VPN profiles

### Added

- **Take over a WireGuard / NetBird profile that's live on another
  machine.** When the same network profile is shared over sync, only
  one machine can hold its userspace tunnel up at a time. Try to
  connect through a profile another machine already has up and the app
  now offers to take it over: it writes a kill request through sync,
  shows a countdown while the other machine tears its tunnel down, then
  connects - no more racing the disconnect button not knowing what's
  happening on the other end. "Connect anyway" is still there if you
  really want both up. Presence is published through the existing sync
  channel (a small plaintext presence file, no secrets), so it only
  works when sync is configured; single-machine users see nothing new.
  The take-over offer now covers every connect path - saved
  connections, bulk connect, dynamic-folder hosts, and a manual
  dynamic-folder refresh - not just single saved connections.

- **NetBird device name defaults to "<hostname>.ssh-tool".** The
  create form pre-fills the device name from this machine's hostname so
  a peer is recognisable in the NetBird dashboard and distinct per
  machine, instead of every peer registering as a bare "ssh-tool". Still
  editable before saving; a profile left blank falls back to the same
  derived name at connect time.

- **Dynamic-folder hosts and guests sort by name.** Proxmox (and other
  provider) entries render alphabetically now, case-insensitive and
  numeric-aware (web-2 before web-10). Guests are one flat alphabetical
  list across the whole cluster - in a multi-node Proxmox setup you find
  a VM by its name, not by which node it runs on.

- **See and free a busy profile from Settings.** Settings -> Network
  profiles now shows an "up on <machine>" badge for a WireGuard profile
  whose tunnel is live on another synced machine, with a "Disconnect on
  <machine>" button that asks that machine to drop it - a plain hand
  free-up without bringing the tunnel up locally (distinct from the
  take-over the connect flow offers).

### Fixed

- **"Tunnel running on another machine" never showed.** Presence
  identified each machine by a UUID kept in the store - which the store
  syncs, so both machines ended up with the SAME id and each read the
  other's presence record as its own, hiding the conflict entirely.
  Presence now identifies a machine by its stable hardware/OS id (the
  same value the auto-unlock sidecar is bound to), which never travels
  through sync, so two machines sharing a profile always differ.

- **Network profiles didn't sync.** Two independent gaps, both fixed:
  creating / editing / deleting a WireGuard / NetBird profile didn't
  mark the profile as changed, so auto-sync never pushed it; and even
  when a snapshot did carry a profile, the live pull (the no-restart
  apply) mirrored every table EXCEPT network_profiles, so the pulling
  machine got the connections that inherit a VPN profile but never the
  profile itself. The visible symptoms were profiles that never arrived
  on the other machine and inventory folders logging "network profile
  <id> not found" on every refresh (a connection's inherited profile
  pointing at a row that never came across). Profiles are now part of
  the sync change signal AND the live-pull mirror. The upgrade
  re-baselines silently: a machine that already has profiles pushes
  them on next launch; a machine without any doesn't push an empty
  update over one that has them.

## [0.48.2] - No console flash on Windows

### Fixed

- **Opening Settings -> Network profiles briefly flashed a console
  window on Windows.** The version check that shows the installed
  NetBird helper's version spawned it without hiding the console;
  it's now suppressed, like the tunnel process already was.

## [0.48.1] - Version-stamp fix

### Fixed

- **v0.48.0 was stamped "v0.48.0-rc2" internally.** The release build
  ran while the rc2 tag still sat on the same commit as the release
  tag, and the version derivation picked the wrong one. Cosmetically
  that showed the wrong version in Settings -> About; more importantly
  it broke the NetBird plugin download, which looks for the helper in
  the release matching the app's own version - and rc2 had been
  deleted. Builds now stamp the exact tag that triggered them. Update
  from v0.48.0 to get a correctly-stamped app and a working plugin
  download.

## [0.48.0] - Network profiles: WireGuard + NetBird

### Added

- **Userspace VPN profiles.** Route a connection's first SSH hop
  through an overlay VPN so you can reach hosts on a private network -
  a client's WireGuard, a Hetzner internal network, a NetBird tailnet -
  without a system-wide VPN. Everything runs in userspace: no TUN
  adapter, no admin rights, no system routes, and several tunnels can
  be up at once. Manage profiles in Settings -> Network profiles;
  assign one to a folder or connection via its Network setting, which
  inherits down the tree so a whole client folder can go through one
  tunnel. A pane whose hop went through a tunnel shows a VPN badge, and
  the status bar lists running tunnels.
- **WireGuard**, built in. Paste a standard wg-quick config; the
  private key and preshared keys live in the vault. DNS servers in the
  config resolve hostnames inside the tunnel. Editing shows the config
  back with secrets as a **KEEP** placeholder so you can tweak without
  re-pasting keys.
- **NetBird**, via an optional plugin. Install it in one click from the
  Plugins card (downloaded from the matching release and checksum-
  verified). A profile takes a management URL, a device name, and a
  setup key (stored as a credential; a + New button creates it inline).
  Unlike WireGuard's single shared identity, each machine registers as
  its own NetBird peer - the right choice for connecting from several
  machines. See docs/netbird-setup.md for which key to use and how
  groups / access policies work.
- **Connect policy per profile.** Always (first hop always tunnels),
  Auto (probe direct first, tunnel only when that fails - direct
  on-site, tunnel remote), or Pause (a kill switch that dials direct
  and stops the tunnel). Tunnels start on demand and stop about two
  minutes after the last session using them closes. Dynamic-inventory
  folders can fetch their provider API through a profile too, for a
  Proxmox reachable only over the VPN.

  WireGuard works everywhere including Android; NetBird is desktop-only
  (its helper is a separate process Android can't spawn). A synced
  WireGuard profile carries one identity across machines - a warning in
  the editor explains the trade-off and points at NetBird for
  multi-machine use.

### Fixed

- **Linux: the app now has an icon and identifies itself properly.**
  The window / taskbar / tray showed no icon and the taskbar hover said
  "wails app"; the tray icon rendered as "...". The app now ships its
  icon, sets its program name and window class to match the launcher
  entry, and the tray uses a PNG the GTK tray can actually draw.
- **Linux: "Restart to apply" after an update now relaunches the app.**
  It used to close and never come back (a manual launch worked) because
  the new instance inherited the closing app's systemd scope and was
  killed with it. The relaunched instance now detaches into its own
  session.

## [0.47.0] - Terminal workflow polish, profile statistics

### Added

- **Jump from a terminal straight to its connection's settings.** New
  gear button in the pane title bar (next to the tunnels button):
  switches to the Connections view with that connection selected,
  ancestor folders expanded and the row scrolled into view. Handy
  when you want to add a port forward or tweak a setting without
  hunting the connection down in a large tree.
- **Profile statistics in Settings -> About.** Connection count (and
  how many have VNC enabled, inheritance included), folders (and how
  many are dynamic), dynamic inventory broken down into hosts / VMs /
  LXC containers / cloud servers, configured tunnels with their
  bookmark count, credentials, open sessions and live tunnels.
- **Expand / collapse all folders.** One toggle button in the
  Connections and Credentials sidebar headers: collapses everything
  when any folder is open, expands the whole tree otherwise.

### Changed

- **The WebGL terminal renderer is now off by default.** On some
  GPUs the WebGL glyph atlas corrupts into garbled glyphs - at times
  spontaneously, with the app sitting idle - so every terminal now
  uses the reliable canvas renderer out of the box. If you had
  explicitly toggled the WebGL setting before, your choice is kept.
  Opting back in (Settings -> Terminal) is worthwhile mainly for
  very heavy output; theme changes now also clear the glyph atlas
  for opted-in users, and Ctrl+Shift+L still forces a clean redraw.

### Fixed

- **Closing a tab or pane leaves the keyboard in the next terminal.**
  After Ctrl+D with auto-close enabled, closing a tab with the X /
  Ctrl+Shift+W, or closing one pane of a split, the promoted
  terminal now receives focus immediately - no extra click before
  you can type.

## [0.46.0] - Open in ssh-tool from the file manager

### Added

- **"Open in ssh-tool" in the file manager's right-click menu.**
  Right-click a directory (or the background inside one) and pick
  Open in ssh-tool: the app opens (or focuses, if already running)
  with your default local shell as a tab, already in that directory -
  like "Open in Terminal", but inside the window that holds your SSH
  sessions. Install/remove it from Settings -> Connection -> File
  manager integration; per-user, no admin rights. Supported in
  Windows Explorer (on Windows 11 it appears under "Show more
  options" - the modern top-level menu needs app signing, tracked in
  the backlog), KDE Dolphin and the GNOME Nautilus Scripts menu.
  Also works from scripts: `ssh-tool --open-dir <path>`. On Windows
  the WSL shell lands in the /mnt/... equivalent automatically.

### Fixed

- **Light terminal themes: the character under the block cursor was
  invisible while the cursor blinked.** The glyph inside the cursor
  is now painted in the theme's background color (a proper inverse),
  in the live terminal and the recording player alike. Dark themes
  were never affected.

## [0.45.2] - Fully automated releases

### Changed

- **Every release, including the Android APK, is now built and
  published by CI.** The APK is compiled and signed in the release
  pipeline with the same key as previous builds (a pipeline gate
  verifies the signature, so a wrongly-signed APK can never ship)
  and attached to the GitHub Release next to the desktop binaries.
- **sshtool.app is now a mirror.** The website follows GitHub
  Releases and this repo's feature manifest on its own; downloads
  for new versions redirect to the GitHub release assets. Nothing
  changes for users - update checks, download URLs and the releases
  page keep working, including for installs older than v0.45.0.
- The Settings -> Updates text now describes the actual check:
  GitHub Releases first, sshtool.app as fallback.

## [0.45.1] - Android opkssh login fix, Apache 2.0 license

### Fixed

- **Android: opkssh login no longer fails on the first try.** After
  confirming the OIDC login in the browser, the app used to show
  "failed to exchange token ... no such host" and you had to close
  the browser and log in again. Android freezes a backgrounded app's
  network while you are in the browser, and the token exchange fired
  into that frozen window. The app now keeps itself network-alive
  for the duration of the login (a "Signing in..." notification
  appears briefly when no sessions are open).

### Changed

- **ssh-tool is now licensed under the Apache License 2.0.** The
  LICENSE, NOTICE and contribution terms are in the repo root.

## [0.45.0] - GitHub home, GitHub Releases updater, Wails alpha2.111

The project now lives at
[github.com/fpenezic/ssh-tool](https://github.com/fpenezic/ssh-tool).
Releases are built by GitHub Actions and published both to
[sshtool.app](https://sshtool.app) and as GitHub Releases.

### Changed

- **Update checks now ask GitHub Releases first.** The in-app updater
  resolves the latest version, download URL, size, sha256 and release
  notes from the GitHub Releases API, falling back to sshtool.app
  when GitHub is unreachable or rate-limited. Nothing changes for
  older installs - they keep polling sshtool.app, which stays
  populated on every release. If you pointed
  `update_check_base_url` at your own server, that still wins and
  GitHub is skipped entirely.
- **Wails bumped to v3 alpha2.111.** Brings upstream stability
  fixes we care about: crashes on long-running Linux sessions under
  frequent asset loads (WebKit calls now complete on the GTK main
  thread), and a Windows crash when restoring the app after WebView2
  suspended during a long minimise. WebView2 component updated to
  1.0.27.

### Internal

- Release pipeline ported from GitLab CI to GitHub Actions; tags
  with a suffix (`-rc1`, `-test`) now land as GitHub prereleases
  for testing and never touch sshtool.app.
- Android: migrated to the new Wails mobile platform-manager API
  (`application.Android.*`) and the renamed `common:biometric`
  bridge event.

## [0.44.0] - Edit existing port forwards

### Added

- **Edit a port forward.** Forwards could be created and deleted but not
  changed - a wrong address, port or description meant deleting and
  recreating. Each forward now has an Edit button that reopens the form
  pre-filled; Save applies the change. The kind (local / remote / dynamic)
  stays fixed - delete and recreate to switch that - and editing a running
  forward notes that it must be restarted to take effect.

## [0.43.0] - Server status readout, scrollback search button

### Added

- **Optional server status in the status bar.** When enabled (Settings ->
  Terminal, off by default), the status bar shows load average, memory,
  disk and logged-in users for the SSH host of whichever pane is focused,
  refreshed every 10 seconds. It runs a small read-only probe (reads
  /proc, df, who) only for the focused session - not every open one - so it
  stays cheap even with many connections, and non-Linux hosts or network
  gear simply show nothing.
- **Scrollback search button.** The per-terminal scrollback search
  (Ctrl+Shift+F) now has a search button in the pane header that toggles
  it open and closed, so it's discoverable without the shortcut.

## [0.42.2] - Keepalive discoverability, scrollback note

### Changed

- **Keepalive is easier to find and understand.** The per-connection (and
  per-folder) keepalive field is relabelled "Keepalive / anti-idle (s)"
  with a tooltip and a short note explaining it sends a periodic SSH
  keepalive so an idle connection isn't dropped by a bastion or firewall.
  Blank inherits the folder's value, 0 turns it off. (The setting itself
  already existed and worked - it was just easy to miss.)
- **Scrollback setting notes the replay limit.** The Terminal scrollback
  hint now explains that while the live on-screen history goes up to
  100000 lines, only about the last 2000 lines replay after a tab is
  detached, re-docked, or the UI reloads.

## [0.42.1] - Clearer port-forward and hostname labels

### Changed

- **Port-forward fields are labelled by kind, with hints.** The create
  form now names the listen side and the target side explicitly per kind
  (local vs remote), so a remote forward no longer shows a confusing
  "Remote host" field for what is actually the local target. Every address
  field has a mouse-over hint, and both default to `127.0.0.1`.
- **Connection "Hostname" is now "Hostname / IP address".** With a tooltip
  distinguishing it from the connection's display Name, so it's clear which
  field is the label and which is the address SSH dials.

## [0.42.0] - Forward bookmarks, opkssh provider + cancel, broadcast fix

### Added

- **Edit SOCKS proxy bookmarks.** A bookmark on a dynamic (SOCKS5) forward
  can now be edited in place - a pencil button on each chip opens the
  inline form seeded with the current label and URL, instead of having to
  delete and re-add it.
- **opkssh provider picker.** The credential's opkssh config now offers a
  dropdown of the providers defined in your YAML, so you can pin which one
  to log in with and skip the chooser. Previously a config with
  `default_provider: webchooser` always opened the first provider (usually
  Google) with no way to choose another - `webchooser` is now flagged as
  unsupported with a hint to pick a provider explicitly.
- **Cancel a stuck opkssh login.** If an OIDC login never finishes - wrong
  config, or you close the browser - the connect used to hang until it
  timed out, with an app restart the only escape. There's now a Cancel
  button next to Connect while a connection is in progress.

### Fixed

- **Broadcast no longer leaks terminal escape codes into other sessions.**
  Running a full-screen program (vim, less) in a broadcast session dumped
  garbage like `^[[>0;276;0c` / `rgb:1111/...` into the other members'
  shells, where it ran as commands. Those were terminal report responses
  the remote program requested; only what you actually type is broadcast
  now.

### Changed

- **Port-forward bind field is labelled per kind.** For a remote forward
  the bind address/port field is now labelled "Remote bind address /
  port", with a tooltip explaining that `127.0.0.1` keeps the listener
  loopback-only and `0.0.0.0` exposes it. Default stays `127.0.0.1`.

## [0.41.1] - Stop auto-sync pushing on every inventory refresh

### Fixed

- **Auto-sync no longer pushes a new generation on every inventory
  poll.** A dynamic-inventory folder (Proxmox, Hetzner, etc.) stamps its
  last-refresh time on every successful pull, and that timestamp was part
  of the change signature that drives auto-sync - so the profile looked
  "changed" after each poll and pushed a fresh snapshot even when nothing
  you edited had changed (generation counter climbing on its own). The
  refresh bookkeeping is now excluded from the signature; a real change
  to a dynamic folder's configuration (or adding/removing one) still
  syncs.

## [0.41.0] - Terminal render fix, VNC over jump hosts, copy toasts

### Fixed

- **Garbled terminal output on large colorized listings.** `ls -l` /
  `ll` of a big directory could render with the shell prompt landing
  mid-listing, lines duplicated or out of order (pressing Enter
  redrew it). The cause was output arriving out of order: each chunk
  carries a cumulative byte counter, but the events that deliver them
  were dispatched on independent goroutines and could overtake one
  another. Output is now reassembled strictly in order on the cumulative
  counter before it reaches the terminal, and the backend drives it
  through a single stream, so a big listing always renders correctly.
- **VNC console froze the whole app.** Opening a console could lock the
  entire UI (you couldn't even close the window). A reactive loop in the
  console-controls wiring spun the render thread; that path was
  reworked so it can't happen.
- **VNC console through a jump host.** A console on a connection with a
  jump host failed unless you were on the VPN - the direct path dialed
  the VNC host straight from your machine, ignoring the bastion. It now
  routes the RFB connection through the jump host, the same as SSH.
- **VNC failures now say why.** A console that couldn't reach its target
  used to show only "Connection closed unexpectedly". It now reports the
  actual reason - jump-host login rejected, host not found, connection
  refused, or timed out.

### Added

- **"Copied" toast on copy actions.** Copying a hostname, port, public
  key, password, terminal selection, etc. now shows a brief
  confirmation. Password copies note the 30-second auto-clear.
- **VNC connect feedback.** While a console connects it now tells you how
  it's reaching the host (direct, via a named jump host, or over an SSH
  tunnel) and gives up with a clear message after a timeout instead of
  spinning forever.

### Changed

- **VNC console controls moved into the tab header.** Status and the
  Fit / Dot cursor / Ctrl+Alt+Del / Reconnect buttons are now inline in
  the header instead of a separate toolbar row, giving the console back
  that vertical space.

## [0.40.1] - Sealing robustness

### Fixed

- **Backup / sync sealing no longer fails when USER isn't in the
  environment.** The machine-bound seal derived part of its key from
  the USER / USERNAME environment variable and errored outright when
  neither was set (some containers, cron, CI). It now falls back to the
  OS account (and finally a constant), so backups and sync snapshots
  seal everywhere. Existing auto-unlock sidecars keep working.

## [0.40.0] - SFTP sync

### Added

- **Sync over SSH/SFTP, not just WebDAV.** Settings -> Sync now has a
  transport choice: keep using a WebDAV server, or store the encrypted
  snapshot in a directory on any SSH server you have. The snapshot is
  still sealed locally (argon2id + XChaCha20-Poly1305) before upload, so
  the server only ever sees ciphertext. SFTP uses an atomic POSIX rename
  for the snapshot swap.
- **SFTP auth, two ways.** Reuse a credential from your vault tree
  (key / password / opkssh - convenient on a machine that already has
  it), or type the auth in directly (password or a pasted private key).
  The inline option is what lets a brand-new machine bootstrap: a vault
  credential wouldn't exist there until the first pull brings it in. The
  host key is verified the same way as any other connection.

## [0.39.0] - Android deep links

### Added

- **`ssh-tool://` deep links work on Android.** "Open in ssh-tool"
  import links (and QR codes) now open the app and run the import, the
  same as on desktop. Cold and warm launches are both handled
  (`launchMode=singleTask`). The Settings URL-scheme registration
  control stays desktop-only - on Android the scheme is bound at
  install time by the manifest, nothing to register at runtime.

### Fixed

- **Android App info no longer shows "Version 1.0".** The gradle
  `versionName` / `versionCode` were the scaffold defaults; they're now
  injected from git at build time, so the OS-level App info matches the
  in-app version.

## [0.38.1] - Android version stamp

### Fixed

- **Settings -> About showed "dev" on Android.** The android build never
  injected the version into the binary (unlike the desktop builds), so it
  fell back to the `dev` default. The git-describe version + commit are now
  stamped in.

## [0.38.0] - Android app id

### Changed

- **Renamed the Android app id off the Wails scaffold default**
  (`com.wails.app` -> `app.sshtool`). Only the installed identity moves;
  the internal package stays `com.wails.app` because the Wails runtime
  hardcodes its JNI exports there. **This installs as a new, separate
  app** - it does not upgrade an existing `com.wails.app` build in place
  and starts with an empty profile. Migrate by sync-pulling into the new
  install, then remove the old one.

## [0.37.1] - Android folder long-press

### Fixed

- **Folder long-press on Android no longer navigates away.** Opening a
  folder's context menu used to also select the folder, which on mobile
  slid in the folder settings pane underneath the menu. The long-press
  now just shows the menu; a new "Folder settings…" item is the
  deliberate way into the settings pane.

## [0.37.0] - Android UX fixes

Live-testing follow-ups on the Android app. Desktop is unaffected -
every change is gated behind a build tag or an `isMobile` runtime check.

### Fixed

- **opkssh login now opens the browser on Android.** The OIDC flow used
  to shell out to `xdg-open`/`open`, which don't exist on android, so
  the login silently never started. The login URL is now routed to the
  system browser via an `Intent.ACTION_VIEW` through the JNI bridge
  (new `WailsBridge.openURL` + a `SetOpenBrowserOverride` hook on the
  opkssh provider). The loopback callback still lands back in-process.
- **Sync pull no longer demands a restart on Android.** There is no
  machine-bound sidecar on android, so a live pull always fell back to
  "restart to apply passwords/keys" - and the Restart button (a desktop
  process re-exec) did nothing on a phone. The pull now reads the vault
  passphrase from the Keystore-backed secure store (when biometric
  auto-unlock is on) and merges the pulled vault in place, so it applies
  live. In the rare auto-unlock-off case it shows a clear "close and
  reopen the app" instruction instead of a dead button.
- **System Back steps through the UI instead of exiting.** Android Back
  (button or gesture) now goes detail -> list, or a secondary tab ->
  connections, by arming a synthetic history entry that `WebView.goBack()`
  consumes. It only exits the app at the root.
- **Folders are easier to expand on a phone.** A plain tap on a folder
  row toggles it (the chevron alone was a tiny touch target and
  double-tap was awkward); rows and the chevron hit area are larger on
  touch screens.
- **Dynamic-inventory entries open their preview on tap.** Tapping a
  dynamic VM/host now slides in its detail pane on mobile (the
  single-pane view previously ignored dynamic-entry selection), and the
  dynamic Connect button shows a "Connecting…" busy state so a slow
  connect doesn't look like a no-op.
- **Hid the desktop-only ssh-tool:// handler registration on mobile.**
  Registering an OS URL handler isn't wired on android; the control
  used to surface its failure as an error. Pulling an archive from a
  URL still works.

## [0.36.0] - Android / mobile app

ssh-tool now runs on Android (and the same code path is ready for iOS).
The desktop build is unchanged - everything mobile is gated behind build
tags and an `isMobile` runtime check, so the Windows/Linux/macOS app
behaves exactly as before.

### Terminal rendering fix (desktop + mobile)

- **No more "hieroglyph" corruption.** Garbled / overlapping glyphs that
  occasionally appeared after a font-size change or when toggling
  broadcast were a stale WebGL glyph-atlas. The atlas is now cleared on
  every font-size change (Ctrl+wheel) and on any broadcast-membership
  change, so the next paint always re-rasterises cleanly. On mobile the
  WebGL renderer is off by default (the Android WebView's WebGL atlas is
  flaky); the DOM/canvas renderer is used instead.

### Password fields

- **Show/hide toggle on every password field.** The eye icon that already
  existed on a couple of fields now appears on all of them - vault
  unlock/create, connection and credential passwords, sync and
  import/export passphrases, API token secrets, VNC credentials.

### Android (new)

- Boots as a real app ("ssh-tool" with its own icon), unlocks the vault,
  manages connections, and opens SSH sessions with a full terminal - all
  on the same Go core and Svelte UI as the desktop.
- **Biometric vault auto-unlock.** The passphrase is stored in the
  device's hardware-backed keystore (EncryptedSharedPreferences) and
  unlocked with fingerprint / face. Opt in with the checkbox on the
  unlock screen; falls back to the typed passphrase.
- **Sessions survive backgrounding.** A foreground service (with an
  ongoing notification) keeps SSH sessions connected while the app is in
  the background, instead of the OS suspending the process and dropping
  the sockets.
- **On-screen key bar.** A soft-keyboard accessory row supplies the keys
  a phone keyboard lacks - Esc, Tab, Ctrl/Alt (latching), arrows,
  Home/End/PgUp/Dn, pipe/slash/tilde/dash, and ^C/^D/^Z/^L/^R/^A/^E/^U/
  ^K/^W control combos.
- **Mobile layout.** The two-pane tree+detail view collapses to a single
  pane with a Back affordance; the top nav compacts to icons; Settings
  stacks to one column and hides desktop-only options (local shell,
  external terminal, tray, browser launcher, copy-paste modes). Two-finger
  pinch in the terminal adjusts the font size.

## [0.35.1] - VNC polish + text-selection UX

- **Clipboard sharing between your machine and a VNC console.** Ctrl+V /
  Cmd+V puts your local clipboard onto the remote (then paste with the
  remote's own shortcut); copying in the remote mirrors back to your
  local clipboard. Read and written through the OS clipboard natively,
  since the webview blocks clipboard access over the console canvas.
  Whether the remote adopts an incoming clipboard is up to its VNC
  server - x11vnc / TigerVNC / Proxmox guest consoles honour it; macOS
  Screen Sharing largely ignores incoming clipboard, so paste-into-a-Mac
  is unreliable on that server.
- **Cursor no longer disappears.** Some servers (macOS Screen Sharing)
  send no pointer shape until the screen changes, leaving the cursor
  invisible at first. A dot cursor is now always drawn; toggle it off
  from the toolbar if the server draws its own.
- **VNC console on pinned Proxmox connections.** Pinning a Proxmox guest
  to a permanent connection keeps its console: "Open VNC console" routes
  back through the Proxmox API (it re-finds the guest's node by vmid), so
  you get the real console, not a generic VNC dial.
- **Numpad Enter works in Proxmox consoles.** It was being sent as a
  keypad-Enter the LXC/serial text console ignored; it's now a plain
  Return.
- **The app no longer text-selects like a web page.** Dragging across the
  UI doesn't paint a selection and Ctrl+A doesn't grab the whole window.
  Selection is kept where copying matters - logs, the audit table, code
  and path blocks, the terminal, notes. In the log viewer and audit
  table, Ctrl+A selects just those rows. Inputs are excluded so a
  selection started in a log can't sweep up a nearby field's text.

## [0.35.0] - VNC console: Proxmox + generic, in-app noVNC

- **See a remote desktop or VM console in a tab.** A new VNC console
  renders inside the app via noVNC - no external client, no X server,
  no separate install. It opens as a regular tab alongside terminals
  and local shells (locked to a single full pane - a desktop wants the
  whole tab, so VNC tabs don't split or swap to SFTP). Detaching the
  tab to its own window and redocking works like any other tab.
- **Proxmox VM / LXC console.** Right-click a Proxmox guest (in the
  inventory or its open tab) and pick "Open VNC console" to get the
  guest's screen. It reuses the folder's API token - the app drives
  Proxmox's vncproxy + vncwebsocket for you, honouring
  `insecure_skip_verify` for self-signed clusters. Works for QEMU VMs
  and LXC containers.
- **Proxmox node (host) console.** Hosts work too, but PVE refuses API
  tokens for a node shell, so it needs a real login: set a "VNC console
  login" on the Proxmox dynamic folder (a password credential whose
  name is your PVE user, e.g. `user@ldap`). The app logs in for a
  ticket and opens the node shell.
- **Generic VNC over your own hosts.** Turn on "VNC console" for any
  connection (it's off by default - most SSH hosts have no VNC server).
  Set the RFB port (default 5900) and choose to dial it directly or
  tunnel it through the connection's SSH session (reaching a
  localhost-bound x11vnc / TigerVNC / macOS Screen Sharing on the
  remote's loopback). The login pre-fills from the connection; an
  optional VNC password lives in the vault, and noVNC prompts in-panel
  if the server still needs one (e.g. macOS Screen Sharing).
- The console toolbar has fit-to-window scaling, Ctrl+Alt+Del, and
  reconnect. Pixels flow over a loopback bridge inside the app (no
  secrets in the URL); the webview never needs custom headers or
  TLS-skip.
- **Sync is now schema-skew tolerant.** A live pull between machines on
  different app versions only copies columns both sides have, so a
  newer version's additions (like the VNC fields) never break an older
  version's pull. Unknown settings ride along untouched.

## [0.34.0] - live sync pull, settings polish, htop fix

- **Pulling a synced profile no longer needs a restart.** The pulled
  profile is applied straight into the running app: the store is
  mirrored into the live database and the vault's secrets are
  re-encrypted under this machine's key and merged into the unlocked
  vault. SSH sessions stay open, the UI just refreshes. When the
  status-bar pull pill (or its toast) reports another machine has
  newer data, one tap applies it - no confirm, no restart.
- This machine's own state is never overwritten by a pull: window /
  session layout, "recently connected" order, and the sync
  configuration (server, passphrase, generation) are preserved while
  the rest of the profile is replaced.
- The vault merge uses this machine's auto-unlock passphrase, so for a
  single user with the same vault passphrase on every machine it's
  fully silent. In the rare case the machines use different vault
  passphrases, the connections apply live and only the passwords/keys
  fall back to a one-click restart - never a passphrase prompt.
- **Apply incoming changes automatically** (opt-in, under Settings >
  Sync > Automatic): when another machine pushes a newer version and
  this one is clean, the change is pulled and applied in the
  background - but only while the UI is idle (nothing focused, no
  dialog open), so a pull never rearranges the tree out from under
  you; otherwise it waits for an idle moment or leaves the
  notification.

### Settings

- The whole **Sync** page is reorganised into clear sections (Server /
  Status / Manual sync / Automatic) with plain descriptions instead of
  one dense block.
- **Wide-window layout fixed**: the sidebar now runs full height
  (it used to stop short and leave a blank strip), section cards are
  centred at a readable width instead of floating in empty grey, and
  nav / labels / hints read with more contrast. Settings honours your
  chosen UI font size.

### Terminal

- **Fixed htop / btop ghosting**: full-screen TUIs that repaint every
  tick could leave the WebGL renderer compositing old and new cells
  (header painted over the process list). The glyph atlas is now
  cleared on resize, with **Ctrl+Shift+L** as a manual force-redraw
  for the rare in-place case (plain Ctrl+L stays the shell's
  clear-screen).

### Other

- **Connection-folder editor** now shows unsaved changes (Save * /
  Saved) like the connection editor, and no longer double-toasts on
  save.
- Updated to **Wails v3 alpha.101**, picking up upstream fixes to the
  Windows self-updater (cross-volume temp dir), the macOS screen-info
  crash on display changes, and a Linux asset-server crash.

## [0.33.2] - sync: no phantom push on the first launch after an update

- **Updating the app no longer creates a phantom "update to pull".**
  The sync change signal is a fingerprint string whose internal format
  can shift between versions; the first launch on a new build read the
  old fingerprint as a change and pushed an otherwise-unchanged
  profile, which the other machine then flagged as something to pull.
  The fingerprint now carries a format tag and a format-only difference
  re-baselines silently - no push. A genuine offline edit still pushes.

## [0.33.1] - sync polish: no idle pushes, machine-local state, one-click restart

Follow-up fixes to v0.33.0 from two-machine field testing.

- **No more spurious auto-pushes.** Auto-sync was pushing every few
  minutes (and on every launch) with nothing actually changed. The
  change signal is now a content fingerprint of the profile tables -
  stable across restarts and across machines, moving only on a real
  edit - instead of file mtimes (which a WAL checkpoint bumped) or a
  per-session counter (which reset each launch). Several writers that
  were dirtying the profile without a user change are split out or
  silenced: the audit log moves to its own machine-local database,
  "recently connected" timestamps and the open-tab / window-geometry
  state become machine-local, dynamic-inventory refreshes no longer
  rewrite an unchanged host list, and provider tags now have a stable
  order (a randomised Hetzner tag order was the main culprit).
- **One-click restart after a pull.** Pulling a profile (which applies
  on the next start) now offers a Restart now button that relaunches
  the app for you, instead of a missable "quit and reopen" toast.
  Relaunch is fast again - the parent-exit wait no longer stalls on
  Windows.
- **Sync only carries the profile.** Open tabs and window position are
  per-machine now and no longer travel in the sync snapshot, so a pull
  doesn't rearrange the machine you pulled onto.
- **Settings text larger on Windows.** The Settings panel was cramped
  at the default 13px UI base; its sections render ~8% larger now.

## [0.33.0] - encrypted profile sync over WebDAV

- **Sync your whole profile between machines** via any WebDAV server
  you control (Nextcloud, Apache mod_dav, rclone serve webdav).
  Everything travels: connections, folders, credentials AND their
  secrets (the vault), custom icons, settings, snippets, workspaces.
  Setup under **Settings > Security > Sync**.
- **Encrypted before a single byte leaves the machine.** The snapshot
  is the same sealed envelope backups use (argon2id +
  XChaCha20-Poly1305), locked with a sync passphrase that is
  independent of the vault passphrase. The server stores ciphertext
  plus a tiny meta file with a generation counter - a compromised
  WebDAV host learns nothing. HTTPS is required (plain http only for
  localhost); certificates verify against the OS trust store, so a
  private CA installed system-wide works. No skip-verify toggle, by
  design.
- **Snapshot semantics, git-like guard.** Push uploads this
  machine's profile; Pull replaces this machine's profile (staged
  like a backup restore - pre-restore safety copy kept, restart to
  apply). Push is refused when the remote has changes this machine
  hasn't pulled; Force push overwrites deliberately. No row-level
  merging - a vault cannot be half-merged.
- **Auto sync** (opt-in): pushes ~90 seconds after the last change
  and best-effort on quit (10s cap so a dead network can't block
  exit), and checks the server every N minutes plus at startup -
  wake the laptop from standby and within a minute a toast + a
  pulsing "pull" pill in the status bar tell you another machine
  pushed. Conflicts are never auto-resolved: auto-push steps aside
  when the remote is ahead.
- **One-click pull.** Clicking the toast or the status-bar pill
  pulls right there when this machine has no unsynced changes
  (lossless); with local changes pending it opens Settings > Sync
  so you decide with the full picture.
- **New machine setup**: enter the WebDAV details + sync passphrase,
  Pull, restart, then unlock once with the vault passphrase from the
  source machine (the machine-bound auto-unlock re-arms itself after
  that first unlock).

## [0.32.0] - import hub, archive completeness, creds tree parity

### Import

- **MobaXterm import.** Load a `.mxtsessions` export (right-click
  User sessions > Export in MobaXterm): SSH sessions become
  connections, the bookmark folder tree is rebuilt (existing folders
  reused on re-import), RDP / telnet / VNC entries are counted and
  skipped. MobaXterm's export carries no passwords - attach
  credentials afterwards.
- **PuTTY / KiTTY import.** PuTTY has no export button; run
  `reg export "HKCU\Software\SimonTatham\PuTTY\Sessions" file.reg`
  and load the file. Only `Protocol=ssh` sessions import,
  `user@host` hostnames split into username + host, UTF-16 `.reg`
  files (the `reg.exe` default) are handled. PuTTY stores no
  passwords, so nothing is lost in the move.
- **One Import page.** The three import sections merge into a
  single **Settings > Import** with a source picker: ssh-tool
  archive (default - also hosts the ssh-tool:// handler
  registration), ssh_config, PuTTY/KiTTY, MobaXterm, Devolutions
  RDM. Every import stays additive and safe to re-run.

### Export archive

- **Per-connection passwords now travel.** A password set directly
  on a connection (no credential entry) was silently dropped by
  export. With "include credentials" on it now ships sealed in the
  same encrypted block, and import restores + relinks it - onto
  rows the import created or overwrote, never onto skipped ones.
- **Custom icons now travel.** Folder / connection / credential
  icons ride in the archive (deduplicated by content on import, so
  a logo shared by 200 connections costs one blob). The export
  modal gets a "Custom icons" strip toggle alongside notes / tags /
  color.

### Credentials

- **Cascade delete, properly.** Deleting a credential folder used
  to ask for a typed DELETE and then dump its credentials flat at
  the root. It now shows the same staged confirm modal as the
  connections tree - listing the folder, every credential inside
  and all subfolders - and deletes exactly that, with vault secrets
  and sealed history cleaned up per credential.
- **Folder multi-select.** Ctrl/Cmd+click toggles credential
  folders in and out of a multi-selection, Shift+click ranges
  across the visible list - the same gestures connections (and
  credentials themselves) already had. Delete takes the whole
  selection.
- **Save feedback parity.** Key and password rotation now toast a
  confirmation like every other save in the credential editor.

### opkssh

- **Cert status at a glance.** The credential editor shows what's
  in the vault: "Certificate in vault: issued 2h ago - re-login in
  ~6d22h" (or "re-login on next connect" once overdue). Read-only -
  never triggers a refresh itself.
- **Human-friendly durations.** Max cert age and refresh threshold
  accept free text: 7d, 6d23h, 48h, 90m, spaces allowed. The live
  hint shows exactly what will be saved (storage stays whole
  hours / minutes).

### Fixed

- **macOS: Cmd+Q skipped the quit prompt.** Application-level quit
  bypassed the window-close hook and killed live SSH sessions with
  no warning. Quit now routes through the same "N active sessions
  will be disconnected" confirmation on every platform.
- **Windows: Task Manager name regression mine.** The build-assets
  template still carried the long app description; one regeneration
  would have reverted the v0.29.2 fix. (If Task Manager still shows
  the old name on an updated install, that's Windows' MuiCache for
  the exe path - the binary itself is correct.)

## [0.31.0] - session recording + built-in player

- **Record any session to an asciicast v2 file.** Right-click a
  terminal tab > **Record session** (acts on the active pane; in a
  split tab each pane records separately), or use the palette
  command **Record / stop recording session**. A pulsing red dot
  marks recording tabs. Works for SSH and local shell sessions;
  closing the session finalises the file - it is never discarded.
  Files land in `<data dir>/recordings/` as
  `<connection>-<timestamp>.cast`; the folder is configurable under
  **Settings > Terminal > Session recording**. Start, stop and
  delete are audit-logged.
- **Output only, by design.** Keystrokes are never written to the
  file, so a password typed at a sudo prompt cannot leak into a
  recording. There is intentionally no option to record input.
  Mid-session resizes are recorded so playback reflows exactly
  where the live terminal did.
- **Built-in player.** **Browse session recordings** in the palette
  (or Settings > Browse recordings…) lists every recording with
  date, duration and size. Playback runs on the same terminal
  engine, font and theme as live sessions: play/pause (Space, or
  click the terminal), seek scrubber, 0.5-4x speed, and **Skip
  idle** - gaps longer than 2 s are jumped, so a half-hour capture
  plays in the time the output actually took. Fit-to-window font
  scaling keeps large recorded grids visible; a fullscreen toggle
  gives them the whole window. Text selection and copy (Ctrl+C /
  right-click) work, including inside htop/vim recordings. Files
  are standard asciicast v2, so `asciinema play` works too.
- **Fixed: quit prompt could hide behind a modal.** The "Quit
  ssh-tool?" confirmation rendered underneath the recordings player
  - it now sits above every other layer.

## [0.30.1] - export archive completeness

- **Credential folders survive export/import.** Imported credentials
  used to land flat at the root of the credential tree - the archive
  carried each credential's folder reference but not the folder
  hierarchy itself. Archives now include the credential-folder tree
  and the importer rebuilds it; re-imports reuse existing folders
  (matched by name + parent) instead of duplicating them. Old
  archives still import, just flat - re-export to pick up the
  structure.
- **Dynamic-inventory folders survive export/import.** A Proxmox /
  Hetzner / ... folder used to import as a plain empty folder: the
  provider config wasn't in the archive, and the API-token credential
  it references was never collected for export. Both travel now -
  config (provider, base URL, refresh interval) on the folder, token
  credentials included when "include credentials" is on, with all
  references remapped on import. Cached host entries stay out of the
  archive; the first refresh on the importing side repopulates them.

## [0.30.0] - macOS catch-up

- **ssh-tool:// links work on macOS.** The handler used to be a stub
  that errored (and showed the error as raw JSON). The .app bundle
  now declares the scheme the way macOS expects (Info.plist), the
  Register button forces a Launch Services re-index when needed, and
  the app listens for the Apple Event macOS uses to deliver opened
  URLs - they never arrive as command-line arguments, so the old
  argv-based path couldn't see them at all.
- **Vault auto-unlock works on macOS.** The machine-bound key
  derivation had no macOS identity source (machine-id is a Linux
  file, HOSTNAME isn't set for Finder-launched apps), so the sidecar
  could never be written. It now uses the hardware UUID
  (IOPlatformUUID) - the platform's stable machine identifier.
- **Settings show only what applies to your OS.** The External
  terminal picker (Windows Terminal / PowerShell / cmd / WSL) was
  rendered on every platform; it's Windows-only now, with a short
  note on what macOS (Terminal.app) and Linux ($TERMINAL + fallback
  list) do instead. Tray options are hidden on macOS - minimise goes
  to the Dock and the menu-bar icon already offers Show / Quit - and
  Linux gets a caveat about needing StatusNotifier support (stock
  GNOME wants the AppIndicator extension).
- **No more grey strip above the status bar.** The gap under the
  last terminal row rendered in the app background - obvious on the
  light theme. The terminal host now paints in the terminal theme's
  own background and the bottom padding is slimmer (the old extra
  padding compensated for cell-height estimates the fit logic no
  longer makes).

## [0.29.2] - mac + windows field fixes

- **macOS builds stamp their real version.** `task darwin:build`
  produced binaries that showed "dev" in the status bar - the darwin
  build task never injected the git version like linux and windows
  do. Also fixed a macOS-only frontend build failure: two imports
  resolved to the wrong file on a case-insensitive filesystem
  (`confirmModal` vs `ConfirmModal`).
- **Task Manager now says "ssh-tool".** Windows shows the exe's
  FileDescription as the process name, and ours carried the full
  marketing tagline.
- **Off-screen window rescue.** A rare maximise glitch could warp the
  window outside every display - and the new geometry memory then
  faithfully saved that spot and restored it on every relaunch,
  leaving the app unreachable without shenanigans. Saving now refuses
  minimised/bogus coordinates, and restore checks that a grabbable
  piece of the title bar lands on a real display - otherwise the
  window opens centred on the primary screen at its saved size.
- **Last terminal row could render clipped at some font sizes**,
  looking like the status bar overlapped it. The fit logic estimated
  the cell height instead of reading the renderer's real one, which
  rounds to device pixels; at certain font size / DPI combinations
  the estimate was off by enough to keep a clipped bottom row.

## [0.29.1] - reopen-last-session fixes

- **Dynamic-inventory and local-shell tabs are now reopened too.** The
  first cut only snapshotted plain SSH tabs, so a mixed set came back
  partial (2 of 3, 1 of 3). Dynamic hosts are remembered by their
  provider-stable external id - the internal row id changes on every
  inventory refresh, which is why Proxmox tabs failed with "dynamic
  entry not found" - and local shells by their shell kind.
- **Quitting right after opening a tab no longer loses it.** The
  snapshot used to lag up to a second behind; it now writes almost
  immediately and flushes once more during window teardown.
- **Slow reconnects are attributed.** A host that takes 30 s to come
  up opens its tab visibly late - it used to look like a ghost
  terminal from nowhere. A "Reopening N tabs from the last session"
  toast now fires when the restore starts, and a "Reopened M of N"
  summary follows if some entries failed. Hosts that left the
  inventory drop out of the snapshot instead of erroring on every
  start.

## [0.29.0] - verified updates, palette commands, reopen last session

- **Updates are checksum-verified.** The release manifest has always
  published a sha256 per binary; the app now actually checks it. The
  downloaded update is hashed and compared against the manifest before
  it gets anywhere near the live binary - a mismatch deletes the
  download and aborts the install. After staging, the update modal
  shows "checksum verified" (or a yellow warning if the manifest
  carried no hash, e.g. a custom release server).
- **Update download shows real progress.** Instead of a spinner until
  done, the modal now renders a progress bar with MB and percentage
  while the binary streams in. The Download button shows the asset
  size up front.
- **Update pipeline hardened.** The frontend no longer tells the
  backend what URL to download or which script to run - the backend
  acts only on what its own update check returned. No user-visible
  change, just a smaller attack surface.
- **No more leftover `.old` after a Windows update.** The previous
  binary could linger next to the exe when the old process held its
  file handle a moment too long. The swap script now retries the
  delete, and any survivor is swept on the next launch.
- **Ctrl+K palette runs app commands.** Type `>` (or just search) to
  reach: Open Settings, New local shell tab, Lock vault, Check for
  updates, and Open workspace: X for every saved workspace. Commands
  stay out of the way on an empty query - the `>` prefix narrows the
  list to commands only, VS Code style.
- **Reopen last session's tabs.** On a cold start, if the last session
  had SSH tabs open, the app offers to reconnect them (titles and tab
  groups included) after the vault unlocks - like a browser's "restore
  tabs?" prompt. Settings - Window - Startup switches between Ask
  (default), Always reopen, and Never. Local shells and
  dynamic-inventory tabs are not reopened yet.

## [0.28.0] - window memory, unsaved-changes hint, friendlier errors

- **The window remembers where it was.** On relaunch the app restores
  its previous size, position, monitor (multi-display aware) and
  maximised state instead of always opening at the default size in the
  middle of the primary screen.
- **Save moved into the header with an unsaved-changes state.** The
  connection Save button now lives in the header next to Connect and
  Delete (so it's always visible no matter how tall the form grows -
  e.g. with several jump hops). It's greyed when there's nothing to
  save, tinted yellow with "Save *" when there are unsaved edits, and
  briefly shows "Saved" after saving. A matching hint sits at the
  bottom of the form. Editing a field (a color tag, a username) and
  clicking away is no longer silent.
- **Human-readable error messages.** Errors surfaced from the backend
  used to show the raw JSON envelope
  (`{"message":"...","kind":"RuntimeError"}`). They're now unwrapped to
  the plain message everywhere - port forwards, the credential editor,
  the connection editor and more.
- **Start tunnels and open bookmarks without connecting first.** In the
  Port forwards panel, Start (now "Connect & start") and the proxy
  bookmarks no longer require an open session - they connect for you,
  start the forward, then run, matching what the Ctrl+K palette already
  did. Bookmarks are no longer greyed out when disconnected.
- **Credential editor no longer carries edit mode across entries.**
  Clicking another credential while one was in edit mode left the old
  form open; saving then tried to write the previous credential's name
  onto the new one and failed with a confusing conflict. Selecting a
  different entry now exits edit mode cleanly.
- **"Use different credential" resets between connections.** The
  per-connect credential override panel used to stay open with its
  values staged when you selected a different connection, so it could
  silently apply to the wrong host. It now clears on selection change.
- **Port forwards tidy-up.** The panel moved above Quick actions in the
  connection editor, and the redundant refresh button is gone (live
  status already polls automatically). Bookmark hover is readable on
  the light theme again (was a hardcoded colour that vanished on a pale
  background).
- **Updated Wails to v3 alpha.98** (from alpha.95), picking up upstream
  window-sizing and WebView fixes.

## [0.27.1] - tcpdump decode fixes

- **Row filter now searches decoded content.** The "Filter captured
  rows" box matched only the raw header line, so it missed anything in
  the decode (a CWMP method, a parameter value) and, in verbose mode,
  failed on search terms longer than tcpdump's 16-byte hex-gloss line
  wrap. It now also searches the decoded summary and field values, so
  filtering for e.g. `GetParameterValues` or a parameter path works.
- **No more "CWMP CWMP" rows.** A CWMP continuation segment (the SOAP
  body split across TCP packets, with no method element) used to show
  a meaningless doubled label. It's now labelled `(continuation)` with
  its parameters when it carries any, or declines to a plain HTTP / raw
  decode when it carries nothing useful.
- **Decode-port editor clarifies when it's locked.** The custom
  port-to-proto controls apply at capture start, so they're disabled
  while a capture runs; a short note now says so instead of leaving the
  Add button mysteriously greyed out. (Note: TCP 7547 is auto-detected
  as CWMP, so you don't need an override for the standard port.)

## [0.27.0] - tcpdump: CWMP / TR-069 decode

- **CWMP / TR-069 decoder.** The tcpdump Decode tab now dissects
  CPE WAN Management Protocol traffic (SOAP/XML over HTTP, TCP 7547).
  Each message shows the RPC method (Inform, GetParameterValues and
  its Response, SetParameterValues, Download, Reboot, ...), the Inform
  device identity (manufacturer, OUI, product class, serial) and event
  codes, and the first few ParameterValueStruct Name/Value pairs.
  Falls back to the plain HTTP decode for non-CWMP bodies on the same
  port. `cwmp` (alias `tr069`) is also available as a custom
  port-to-protocol override for ACS setups on non-standard ports.

## [0.26.4] - cosmetic: ASCII punctuation

- **ASCII punctuation throughout.** Every em-dash, en-dash and Unicode
  minus across the codebase, docs and UI strings is now a plain ASCII
  hyphen. No functional change; purely a consistency / house-style
  pass. (Deliberate UI glyphs like arrows, middots and check marks are
  unchanged.)

## [0.26.3] - tcpdump on busy hosts: memory, CPU, bandwidth + window title

The headline is that tcpdump captures on a busy host are now sane.
Previously a continuous capture on a high-traffic interface pushed the
app's memory into the tens of GB within seconds (enough to OOM the
machine), pinned a CPU core, and pulled tens of Mbit/s over the SSH
link. All three are fixed.

- **Memory stays flat.** The live packet stream is batched and
  tail-capped on the backend instead of streamed one event per packet,
  and the live list renders only the recent tail with the heavier
  flows/decode groupings computed only when their tab is open. Memory
  now holds steady regardless of packet rate or capture duration.
  (The v0.26.2 note about this was premature - it bounded one internal
  table but missed the real causes; this is the actual fix.)
- **Far less SSH bandwidth.** Two changes cut the wire volume
  dramatically on a busy capture:
  - The **SSH control connection is now excluded by default.**
    Capturing over the same SSH session is a feedback loop - every
    captured packet is streamed back over SSH, which generates more
    SSH packets that get captured, and so on. The capture now drops
    its own session's traffic automatically (works on any SSH port).
  - A **snapshot length** is applied so tcpdump no longer ships every
    packet's full payload over the link when the view only needs
    headers (and a short payload window in verbose mode for DHCP / DNS
    / TLS SNI).
- **High-rate nudge.** If packets arrive faster than you can read,
  a dismissible banner suggests adding a BPF filter. It does not stop
  the capture.
- **Readable live view.** The flat view is a plain scrollable list,
  newest at the bottom, that auto-follows the tail unless you scroll
  up. The packet count shows in one place (the footer) and no longer
  flickers.
- **Window / taskbar title shows the active connection.** The OS
  window and taskbar entry now read e.g. `myhost - ssh-tool` for the
  active terminal tab, and the section name on the other views.

## [0.26.2] - credential pane polish, tcpdump analyzer bounds

- **Bounded the tcpdump insight analyzer's state.** Its per-flow
  tracking and de-dupe tables could grow with the number of distinct
  connections seen. Idle conversations are now evicted and both
  tables are hard-capped. (This was billed as the continuous-capture
  memory fix but only addressed one structure - the real fix lands
  in 0.26.3.)
- **Unmask password fields.** Every password / secret / passphrase
  input in the credential editor (new password, key passphrase, API
  token secret, rotation fields) gains an inline eye toggle so you
  can reveal what you typed before saving.
- **"Used by" entries jump to the tree.** Clicking a folder or
  connection in a credential's *Used by* list switches to the
  Connections view, expands the ancestor folders, selects the row
  and scrolls it into view - no more hunting for where a credential
  is referenced.
- **Multi-select credential drag & drop.** Dragging a credential
  that's part of a multi-selection now moves the whole selection
  into the target folder, not just the grabbed row (matching the
  connections tree).
- **Clearing a credential hint sticks.** Emptying the Hint field and
  saving previously snapped back to the old value; the cleared hint
  now persists.
- **Accurate icon usage counts.** The icon picker's "in use" badge
  now counts credentials too, alongside folders and connections.

## [0.26.1] - tcpdump follow-ups

- **Find your captures.** The status-bar tcpdump segment now lists
  every active capture in a picker (connection name, which tab it's
  on, interface, packet/insight counts, live/background state) so
  you can jump straight to any of them - not just the focused one.
  A single capture still opens directly on click.
- **Default to `any`.** A new capture pre-selects the `any`
  pseudo-interface so you start by seeing all traffic regardless of
  which device it rides; narrow to a specific NIC once you know.
- **Clearer "tcpdump missing" error.** A host without tcpdump (or
  with it off PATH) now reports "tcpdump not installed on the remote
  host (or not on PATH)" instead of a bare "exited with status 127".
  Covers bash, dash/Debian and the exit code with no stderr.

## [0.26.0] - tcpdump network insights, background captures

**Network-health insights.** The tcpdump panel grows an
**Insights** tab (on by default) that runs a passive analyzer over
the live packet stream and flags routing / wrong-interface
problems as they happen:

- **UDP reply from a different source IP** - the classic
  0.0.0.0-bound-service symptom, where the kernel's return route
  egresses a different interface than the request arrived on and
  the client drops the answer.
- **TCP SYN with no reply** (half-open), **ICMP
  unreachable / redirect / TTL-exceeded**, **ARP for an off-subnet
  address**, **repeated TCP resets**.

Each routing-related finding has a **Check route** button that
runs `ip route get <dst> [from <src>]` on the host and shows the
interface, source IP and gateway the kernel would actually use -
the ground truth for "is traffic leaving the wrong interface".
TCP flag-based checks need Verbose on (brief output omits flags);
UDP / ICMP / ARP work in either mode.

**Background captures that survive detach.** A capture is now tied
to its session, not the window or pane that started it:

- Minimise a capture (the `-` button) and it keeps running in the
  background - the modal hides but packets, Insights and counters
  keep flowing. The bottom **status bar** gains a pink activity
  segment with the running packet/insight totals (click to
  restore); the pane's tcpdump icon shows a small green dot.
- Splitting, SFTP-splitting, closing one side of a split, and
  switching tabs no longer interrupt a running capture.
- **Detaching a tab** to its own window keeps the capture alive;
  the new window re-attaches automatically, pulling recent history
  from a backend ring buffer and continuing the live stream.
- A capture's context (interface, BPF filter, verbose / insights /
  continuous, packet count) shows in a status line under the modal
  header and is restored on re-attach, so you never lose track of
  what's running where.

**Continuous mode.** A new toggle runs tcpdump without a packet
cap, for long-lived captures (and the only way to keep one running
long enough to detach). Capped captures that hit their limit now
say so explicitly instead of looking like they crashed.

**Fixes.**
- TCP packets are now classified correctly (tcpdump prints them
  with a `Flags [...]` field and no literal "tcp" token), so the
  half-open and RST-storm detectors actually fire on real
  captures.
- Non-BOOTP traffic that tcpdump mislabels as DHCP (PacketCable /
  DOCSIS provisioning rides UDP port 67 too) is detected and left
  as a plain UDP row instead of rendering a bogus DORA transaction
  with scrambled IPs. The filter keys on the packet header, not
  the port, so genuine DHCP on non-standard ports still decodes.

## [0.25.0] - Multi-broadcast, v0.16 security follow-ups, quick wins

**Multi-broadcast groups.** The single global broadcast set
becomes a map of named groups. Open the broadcast manager, pick
a group from the dropdown (or hit "+ New group"), drop sessions
into it. A session can sit in zero, one, or several groups;
keystrokes from any member fan out to the union of every group
it belongs to. The legacy default group stays - existing
single-group call sites work unchanged.

Visual cues throughout:
- The peach corner badge on broadcasting panes adds an inline
  pill listing the groups (`⊕ BROADCAST [ops, default]`); hover
  for the full list when truncated.
- Tab labels grow a small peach pill next to the radio glyph
  when the tab's sessions span 2+ groups (`ops,dr`).
- Pane toolbar tooltip names every group the session belongs to.
- Manager dropdown shows the per-group member count; status-bar
  pill shows the unique total across every group.

Manager UX:
- "Show sessions in other groups" toggle (off by default)
  hides candidates already in another group so the picker stays
  focused. Sessions in the active group always show so they can
  be unticked.
- Select all / none / invert operate on what's visible - never
  silently pull in hidden cross-group members.

Groups live in memory on the backend only; persistence across
restarts tracked in TODO.

**Reconnect button on disconnected panes.** A prominent blue
inline pill renders next to the disconnect hint when a pane
loses its session. One click tears down the dead handle and
opens a fresh session bound to the same connection.

**Connect auto-retry on transient failures.** A first connect
attempt that trips DNS / connection-refused / network-unreachable
/ timeout / connection-reset now triggers one silent retry after
800ms before surfacing the error. Auth / handshake / host-key
failures never retry - those are deterministic.

**Vault-locked detected during connect.** When an SSH attempt
fails because the credential's secret couldn't be decrypted
(the vault is locked, not the secret missing), the backend now
emits a typed event the frontend listens for: VaultGate re-pops
and a toast names the connection that was blocked. Previously
the user saw "password missing in vault" with no obvious next
step.

**Jump-chain hover tooltip.** Connection rows in the tree show
`hostname` plus, when a jump host applies through the folder
cascade, `via bastion1 -> bastion2` on hover. No click needed.

**Inherited settings shown inline in the editor.** Username,
port, credential, and jump chain inputs in the connection
editor render an italic "inherited from <folder>: <value>"
hint underneath whenever the field has no override. The
placeholder also picks up the inherited value so the input
visually previews what would be used. Replaces the old
collapsed "Resolved settings" raw-JSON dump at the bottom of
the form.

**Vault Lock in Settings → Vault.** Manual "Lock now" button
in the Vault settings panel, next to the auto-lock minutes
slider. Hits `VaultLock(true)` (forgets the sidecar so the
next launch prompts too) and dispatches the same window event
the auto-lock timer fires, so VaultGate re-prompts immediately.

**Dynamic-folder error retry.** The red `!` dot next to a
broken dynamic folder is now a button - click triggers an
immediate refresh, and the dot clears on a successful pull
(the folder metadata is re-fetched alongside the entry list).
First expand of a folder with a stored `last_error` also pops
a one-time toast so the dot doesn't get missed.

**Dynamic inventory bulk connect.** Ctrl-click selects multiple
dynamic entries (existing); Enter on a selected one now opens
every selected entry in parallel via
`connectionActions.connectDynamicMany` instead of just the
focused row. Partial failures land per-row in the existing
last-connect-error map.

**Filter-aware shift-click range.** Type "vpn" to narrow the
tree, shift-click two visible matches - the range walker
honours the active name / tag filter so only visible rows get
picked up. Previously the walker walked the underlying tree
order and pulled in invisible rows between anchor and target.
Applies to connections, folders, and dynamic entries.

**Layout: tab rows wrap when the window is narrow.** The root
nav row (Connections / Credentials / Settings / Terminal /
Local shell / Search) and the per-tab session bar both grow to
fit however many rows the layout needs. Used to clip at a
fixed grid height; long-named connection clusters now wrap to
a second row instead of disappearing off-screen behind a
scrollbar.

**SQLite "database is locked" fix.** The modernc/sqlite pool
allowed concurrent writers, so an editor save that landed
mid-dynamic-refresh hit SQLITE_BUSY instantly. `busy_timeout`
goes to 5 s and the pool caps writers at 1 (SetMaxOpenConns(1))
so SQLite serialises transactions itself; WAL keeps readers
wide.

**Security follow-ups (v0.16 audit Medium findings):**
- **Vault heap zeroing on Lock.** In-memory mirror switched
  from `map[string]string` to `map[string][]byte`. Lock wipes
  every cached buffer with zeros before delete; Put overwrites
  the previous value on rotation. A crash dump after Lock now
  sees zeros, not plaintext.
- **Vault ciphertext padding.** Plaintext gets length-prefixed
  and zero-padded to 60 / 1020 / 4092 / 16380 bytes before
  AEAD seal (or next 16 KiB multiple for larger secrets). An
  attacker with file-read but no key can no longer fingerprint
  short-vs-long passwords by file size. Legacy entries open
  fine and re-pad on next Put.
- **Pre-auth banner buffered until host key verified.** The
  SSH BannerCallback fires *before* HostKeyCallback returns;
  painting it raw lets an unverified peer drop VT100 sequences
  (cursor jumps, title set, color reset) into the user's
  terminal. Banner now accumulates into a buffer per hop and
  only flushes after `ssh.NewClientConn` succeeds.
- **Pending-restore staged files encrypted.** Between
  `Restore()` and the swap that `ApplyPending()` runs at next
  start, staged `store.db` + `vault.enc` previously sat as
  plaintext under `pending-restore/`. They're now sealed with
  the same passphrase the user proved at restore time; the
  passphrase itself is sealed under the machine+user key so the
  next startup decrypts without re-prompting. A stolen
  pending-restore directory off the machine decrypts nothing.
- **Sidecar v2: real DPAPI on Windows, machine-id strict on
  Linux.** Auto-unlock sidecar no longer derives its key from
  `%COMPUTERNAME%` or hostname. Windows builds wrap with
  `CryptProtectData` (user scope); Linux requires
  `/etc/machine-id` and refuses to write v2 without it (v1
  fallback for containers etc still works). macOS keeps v1
  until Keychain integration lands.

---

## [0.24.0] - Tcpdump: 8 new decoders, custom port mapping, any-iface

**Eight new protocol decoders** in Verbose mode: HTTP (request +
response, method/path/Host/UA, status code/reason/content-type),
ICMP/ICMPv6 (echo, unreachable, time-exceeded, NDP), SSH banner
(client + server software version), NTP (mode/version/stratum),
SNMP (v1/v2c/v3 + community string + PDU tag), LDAP (op +
messageID), SMB (SMB1/2/3, encrypted SMB3, command name), MQTT
(packet type + PUBLISH topic). Each lands in the Decode tab as a
typed row with its own color in the proto column. DHCP / DNS /
ARP / TLS-SNI from earlier releases are unchanged.

**Custom port → proto mapping.** Top of the tcpdump modal now
has a chip row (Verbose only) where you teach the decoder about
non-standard ports - pick a port, pick a proto, hit Add. Now an
HTTP server on 9000 or an MQTT bridge on 1885 dissects properly
without forking tcpdump. Sent to the backend as
`port_overrides` on TcpdumpStart.

**"any" interface.** The interface dropdown now includes
Linux's `any` pseudo-iface up front. tcpdump supports it but
the kernel doesn't expose it through `/sys/class/net`, so it
never showed. Pre-select still picks a real NIC so a plain
Start doesn't quietly fleet-capture.

**Tcpdump memory bloat fix.** Two parts:
- Frontend: incoming packets now batch through a
  requestAnimationFrame queue, so a 1000 pkt/s burst triggers
  ~60 reactive Svelte updates per second instead of 1000. The
  in-memory cap also drops from 2000 to 800 in Verbose mode
  because each packet's payload + decoded fields runs ~5x
  larger than brief mode.
- Backend: hard cap of 256 lines on the verbose continuation
  buffer so a malformed stream or a giant hex dump can't grow
  payload without bound.

**Flow detail light-theme fix.** The expanded "flow packets"
panel inside the Flows tab had a hardcoded near-black
background (`#0e0e16`) that ignored the theme switch. Routes
through `var(--crust)` now, so light theme stays light.

**Decoder helpers refactored.** `findIPStart` auto-detects L2
vs L3 captures (`tcpdump -X` is L3 most of the time; -e or
some platforms include a 14-byte Ethernet header). The
previous helpers assumed L2 and silently returned -1 on L3
dumps, killing every text-protocol decode. `extractASCIIPayload`
now parses the hex column directly rather than guessing where
tcpdump's ASCII gloss starts.

---

## [0.23.2] - Local shell defaults, archive file picker, UI polish

**Local shell follows Settings.** The top-bar **Local shell**
button used to always hand `""` to the backend, which resolved
to the first available shell per platform (WSL on Windows
whether you wanted it or not). It now follows a new
`local_shell_kind` setting. The button label shows the current
default (e.g. `Local: WSL`, `Local: PowerShell`), the dropdown
chevron got a "Default for plain click" selector, and Settings →
Connection has a matching radio list filtered to the current
platform (no WSL row on Linux).

**Import archive: file picker.** Settings → Import archive
got a **Load file…** button next to Fetch. Pops a native open
dialog and reads the archive's contents into the textarea so
you don't have to copy-paste a 5 MB TOML by hand. 32 MiB limit
keeps a stray binary pick from freezing the renderer. The
chosen path is shown under the textarea for verification.

**Color picker custom hex actually applies.** Custom hex
override didn't reach the parent's editing state when the user
clicked Save before the input blurred (race in some WebView2
builds). Apply now fires on every keystroke as soon as the
value parses as a valid hex. Auto-prepends `#` when missing so
pasted `a9a9a9` works the same as `#a9a9a9`.

**Search button label trimmed.** The `Ctrl+K` pill next to
Search in the top bar looked cramped and was redundant with the
hover tooltip - removed. Search button is now just the icon +
"Search".

**Button heights aligned.** The Connect / Use different
credential / Delete trio in the connection detail header didn't
line up because `.ghost` painted a real 1px border while the
base `button` had `border: 0`. Base now uses
`border: 1px solid transparent` so every variant lands at the
same height, with `line-height: 1.2` for predictable vertical
sizing.

**`Ctrl+S` save-row label removed.** The Save row in the
folder / connection editor had a far-right `Ctrl+S` hint that
sat awkwardly aligned and added noise next to the prominent
Save button. The shortcut still works.

---

## [0.23.1] - In-app dialogs everywhere, tree shift-select fixes

**Native dialogs replaced.** Every remaining `window.confirm` and
`window.alert` call site now routes through the in-app
`PromptModal` / `ConfirmModal` / toast helpers introduced in
0.23.0. The ugly `wails.localhost says` chrome won't appear from
credential / port-forward / SFTP / palette / settings / update /
dynamic-entry flows anymore. Error popups become non-blocking
toasts; destructive confirms render with a red action button at
z-index 2000 above every editor overlay.

**Palette → terminal focus.** Closing the command palette
(Ctrl+K) or the snippet palette (Ctrl+Shift+P) with Escape now
returns focus to the active terminal so you can keep typing
without an extra click. Focus is only stolen when the terminal
view is current; opening a palette from Settings / Connections
still leaves focus where it was.

**Folder shift-click selects ranges.** Holding Shift while
clicking a folder row in the connections tree now selects the
range between the current anchor folder and the clicked target,
matching the existing behaviour for connections. Ctrl/Cmd-click
still toggles individual folders. Same range support was added
to credentials so you can multi-select credentials across folder
boundaries for batch delete.

**Cross-folder connection range fixed.** Shift+clicking a
connection that lived under an expanded grandchild folder was
selecting the wrong span (or nothing at all) because the flat
index used by the range walker didn't match the on-screen order.
The flat index now descends into subfolders first, then emits
sibling connections - matches what the user sees.

**Export archive: orphan parent_id fix.** Exporting a subtree
(quick-share or Settings panel) or a hand-picked set of
connections used to write `parent_id` / `folder_id` references
that didn't exist inside the archive itself. The importer's
defensive "place at root" fallback kicked in, dropped every
top-level folder under root, and emitted a long warnings list.
The exporter now strips those references at write time so the
import lands cleanly.

---

## [0.23.0] - Dynamic-to-static conversion

**Pin dynamic host as connection.** Single-entry detail pane gets
a **Pin as connection…** button that promotes a dynamic
inventory host into a permanent connection inside the same
folder. The new row carries any lifted Ansible vars
(`ansible_user`, jump chain) into its overrides; the per-attempt
credential override (if set) becomes the connection's
default credential. The pin is recorded in a new
`pinned_dynamic_entries` table - future inventory refreshes
skip the original `external_id` so the host doesn't appear
twice (once as the real connection, once as a dynamic ghost).
Deleting the pinned connection drops the pin via FK cascade and
the next refresh re-includes the host as a dynamic entry, so the
operation is reversible without a dedicated Unpin button.

**Convert dynamic folder to static.** Inside the dynamic folder
editor, a new **Convert to static…** action snapshots every
current host into a regular connection in the same folder, then
strips the provider link entirely (drops the `dynamic_folders`
row, clears cached entries, stops the refresh timer). The base
folder stays in place so inheritance keeps working for the
freshly-created connections. Useful when you're handed a one-off
Ansible inventory that won't change again, or when you want to
freeze a cloud provider's snapshot before retiring the API
token. Irreversible from the UI; existing pinned connections are
left untouched.

**Schema.** Migration `v15` adds `pinned_dynamic_entries`.

---

## [0.22.0] - Ansible inventory, password history, security hardening, UX polish

**Ansible static-inventory provider.** New dynamic-folder provider
reads a local `.ini` or `.yml` inventory file (extension picks
the parser) and surfaces every host as a flat dynamic entry,
with every group it belongs to as a tag. Per-host
`ansible_user` / `ansible_port` / `ansible_host` lift into SSH
overrides at connect time. Jump host parsed out of
`ansible_ssh_common_args` / `_extra_args` (`-J`, `ProxyJump=`,
and `ProxyCommand=ssh -W` shapes recognised). Dedicated
**Jump host credential** picker on the folder config (target
host creds rarely authenticate on the bastion) and per-connect
override for the jump host + jump credential. Native file
picker for the inventory path. New entry kind `server` (icon:
Server tower) so Ansible hosts don't carry the misleading "VM"
badge - consistent VM / LXC / Server icons across the tree,
Ctrl+K palette, and detail-pane header.

**Password / API-token history.** Every successful rotation now
snapshots the previous secret into a sealed vault entry (same
master key as the live credential) and records a row in the new
`credential_secret_history` table. The credential detail panel
gets a collapsed **Previous secrets** section listing the last 5
rotations newest-first: per-row Reveal / Copy buttons with the
same 30-second auto-clear as live reveals, and a × to forget a
single snapshot. Retention is hard-coded at 5 for now (slider
follow-up later). On credential delete every history vault
entry is purged alongside the live one. Schema bumped to v14.

**Quick palette polish.** Label always shows the entry's
canonical name (folder path + name) - typing a tag no longer
makes every matching row read as that tag. Tag chips render
in the sub-line with the matching one highlighted yellow so
the user still sees *why* a row matched. Dynamic entries are
indexed by tags too; auto-connect chain on bookmark click
opens the SSH session, starts the tunnel, and launches the
browser in one shot.

**Sidebar tag filter** narrows down by tag substring across
both regular connections and dynamic entries. `TreeNode`
respects the same match when expanding a dynamic folder so
only matching hosts show under the bucket.

**Security follow-ups (from the v0.16.0 audit).**

- **SSH agent socket path now validated** before we dial it. Any
  UNIX socket on the same machine would previously be dialled as
  if it were the user's agent and asked to sign challenges. We
  now require the path resolves to a real socket inode (not a
  symlink), is owned by the current user, and its parent
  directory is owned by the current user with permissions no
  looser than 0700. No-op on Windows where the agent is a named
  pipe with OS-managed ACLs.
- **Host-key challenge has a 2-minute timeout.** If the user
  closed the modal without responding (frontend bug, hard
  crash, or a deliberate hang), the connect goroutine sat on
  the response channel until app shutdown, holding a half-open
  SSH handshake. The callback now `select`s on the channel,
  context cancel, AND a 2-minute fallback that logs and
  rejects.
- **opkssh provider YAML is validated before the OIDC flow
  fires.** Hostile YAML pasted into the credential's config
  editor used to be honoured as-is: an attacker-controlled
  `issuer` could redirect the user's identity to a hostile
  IdP, and a non-loopback `redirect_uris` entry would
  exfiltrate the auth code (and any access_token) to an
  attacker host. We now require the issuer is `https://`
  (loopback `http://` allowed for OIDC dev work), every
  redirect_uri is loopback (`localhost`, `127.0.0.0/8`,
  `::1`), and the same checks run against the optional
  `remote_redirect_uri`. Per-rule unit coverage in
  `opkssh_validate_test.go`.

**Quality-of-life polish.**

- **Toast notification system.** Bottom-right corner host renders
  short non-blocking confirmations (`saved`, `failed: …`, etc.).
  DetailPane Ctrl+S, credential save / rename / change-type /
  API-token rotation / opkssh-config save / credential create
  now all fire a toast - visible regardless of where the Save
  button has scrolled.
- **About panel shows the live schema version** instead of a
  hard-coded "migration 10". Backend resolves `SchemaVersion()`
  from the store and ships it in `AppVersion()`; future
  migrations no longer require a doc update.
- **Status-bar version pill jumps straight to About.** Previously
  it opened Settings on the user's last-active section. The
  Workspaces "Manage…" link uses the same new
  `view.setTabSettingsSection()` helper.
- **Documentation refresh.** USER_GUIDE picks up the new
  shortcuts, tunnels-from-terminal flow, status-bar tunnels +
  toasts, and the auto-connect bookmark behaviour. `gotchas.md`
  archives the recent Windows-update CMD-window, xterm
  Ctrl+Tab, tab-focus-restore, palette-stopPropagation, and
  detach/redock-pane-tree traps.

---

## [0.21.0] - tunnels & bookmarks from terminal view

**Per-pane tunnel popover.** The SSH-only toolbar group on every
pane header gains a cable-icon button that opens a compact
popover listing every port-forward configured on the pane's
connection. Each row has a Start/Stop toggle that operates on
the pane's own session; dynamic (SOCKS5) forwards expand to show
their bookmarks, and each bookmark is one click away from
opening in the isolated browser (auto-starting the SOCKS5
tunnel first if it's down). The button shows a small green
badge with the running-tunnel count when at least one forward
on this session is up, otherwise no badge. Disabled when the
session isn't connected - the popover stays read-only rather
than auto-reconnecting.

**Quick palette indexes tunnels and bookmarks.** `Ctrl+K` now
matches forward descriptions and bookmark names alongside
connections and folders. A matched forward row shows
`↵ start` / `↵ stop` depending on its current state; a
bookmark row shows `↵ open` and routes through the SOCKS5
listener (auto-starts it first if needed). Forwards and
bookmarks are excluded from the empty-query view and given a
small ranking penalty so a query that matches both a host and a
tunnel description surfaces the host first. Search hits across
description, parent connection name, and "tunnel" /
"bookmark" / "browser" synonyms.

Backend gains `ForwardsListAll()` so the palette can build its
index in one IPC instead of one-per-connection.

### Bug fixes carried in this release

- Auto-update on Windows left a stray CMD window open after the
  app restarted. `DETACHED_PROCESS` only severs the parent's
  console; when the helper executes `cmd.exe` (a console-subsystem
  binary), cmd allocates its own console regardless. Swapped to
  `CREATE_NO_WINDOW | CREATE_NEW_PROCESS_GROUP` so the helper
  runs invisibly and the window-less behaviour is the actual
  flag, not a side effect.
- `Ctrl+Tab` / `Ctrl+Shift+Tab` / `Ctrl+1..9` did not fire when
  the terminal had focus: xterm's textarea swallowed the
  keystroke before it bubbled to the window-level listener.
  Terminal's custom-key handler now refuses those combos so the
  global shortcut handler in App.svelte gets them.
- Tab switching (via shortcut, `Ctrl+1..9`, or tab-bar click) no
  longer leaves focus on the previous tab's xterm. A shared
  `focusActiveTerminal` helper restores focus to the active
  pane's xterm after two animation frames, gated on the
  `.tab-content.active` host so the right tab's terminal wins.
  The snippet palette migrated to the same helper for
  consistency.

---

## [0.20.0] - tab navigation shortcuts + detach/redock keeps splits

**Keyboard shortcuts for tab navigation.** Five new global combos
on the terminal view:

- `Ctrl+Tab` / `Ctrl+Shift+Tab` - cycle to the next / previous
  tab with wrap-around.
- `Ctrl+1` … `Ctrl+8` - jump straight to tab N.
- `Ctrl+9` - jump to the last tab (Chrome / VS Code parity).
- `Ctrl+Shift+W` - close the active terminal tab. The Shifted
  variant is used so we don't fight readline's `delete-word` in
  the embedded shell.
- `Ctrl+Shift+T` - reopen the most recently closed tab. SSH
  connections are reopened via `sshConnect`; local-shell tabs
  aren't reopenable (their identity dies with the PID) and are
  skipped at close time. The undo stack is capped at 32 entries.

All five only fire when the terminal view is showing so they
don't hijack `Ctrl+1` on the sidebar or steal focus inside
Settings forms.

**Detaching a tab with split panes no longer flattens them into
separate tabs.** The detach IPC used to ship only the
comma-separated session IDs, so the detached window rebuilt the
tab by calling `addTab()` once per session - every split surfaced
as its own bare tab in the new window, and the same flattening
happened on the way back through redock. Detach + redock now
serialize the full `PaneTab` (title, pane tree, group name +
colour) as a URL-safe base64 JSON blob carried alongside the
session list. Both the detached window's bootstrap and the main
window's `window_redock` listener prefer that blob and fall back
to the old per-session reconstruction only when it's missing.
Internal pane / split / tab ids are regenerated on restore so the
moved tab can never collide with ids already in the destination
window.

---

## [0.19.4] - snippet focus + Check now modal

**Snippet palette returns focus to the active terminal.** After a
snippet fires, the palette closes and the view flips to the
terminal - but focus stayed on `<body>`, so the user had to click
into the pane before they could keep typing. The palette now
restores focus to the active `.xterm-helper-textarea` after two
`requestAnimationFrame` hops (waits out the modal teardown and
the terminal view's `display: none → flex` flip).

**Settings → Updates → "Check now" opens the release-notes modal.**
The page no longer pops a Download + Apply pair of buttons next
to the Check button. Instead a successful check with a newer
release available opens the same modal the status-bar pill uses,
giving the user the release notes, Download, and Restart and
install flow in one place. When no update is available a short
"You're on the latest version" line shows inline.

---

## [0.19.3] - audit log: wider table, sort, expand, substring filter

### Audit log

The Settings → Audit log table was cramped, truncated metadata
strings, and the action filter only accepted an exact match
(typing `vault` returned 0 hits because the events are
`vault.unlock`, `vault.rotate`, etc).

Changes:

- The section drops the 780 px width cap and the table expands to
  fill the window.
- Host / port, user, and a target name are extracted into their
  own columns so the row tells you "what host, which user" at a
  glance.
- Long values wrap inside their cells (`word-break: break-word`)
  instead of overflowing the container.
- Time and Action headers are sortable - click to flip direction.
- A per-row "expand" toggle reveals the full key=value blob in a
  grid; collapsed view shows the first two extra fields plus a
  `+N` chip.
- Filter is now client-side over the loaded page (no DB round-
  trip per keystroke) and searches the action, target, **and**
  every metadata value. `vault` matches every `vault.*` event,
  `ssh` matches both `ssh.connect` and `ssh.disconnect`, an IP
  like `10.0.1.5` matches every row that touched that host, a
  username like `root` matches by user. The label changes from
  "Filter action" to "Filter" to reflect the broader match.

---

## [0.19.2] - auto-update fixes

### Updates

**Status-bar "vX.Y.Z available" pill is now end-to-end.** Clicking
it opens the release-notes modal, which now downloads the new
binary and triggers the swap helper in-app, matching what
Settings → Updates already did. Previously the modal's Download
button only opened the system browser, leaving the user to
manually replace the exe.

**"Batch file cannot be found" on Windows install.** The apply
helper was spawned via `cmd /c start "" /b script.cmd` which
resolves the script path relative to whatever cwd cmd inherited
(often the user's Desktop, never the app's data directory). The
helper is now invoked with an absolute path under
`cmd.exe /c <abs>` with the working directory anchored to the
script's own folder. The relaunch inside the helper also pins
its working directory via `start "ssh-tool" /d "<exeDir>" %TARGET%`.

### Known issue

Unsigned binaries trip Microsoft Defender's generic ML detector
(`Wacapew.A!ml`) on a fraction of Windows installs. Code-signing
the release is on the roadmap; in the meantime download links
are SHA-256 stamped and the release page lists the expected hash
so users can verify out-of-band.

---

## [0.19.1] - richer audit metadata, dynamic folder shortcut, provider sort

### Audit log

`ssh.connect` and `ssh.connect.dynamic` now record `host`, `port`,
and `user` alongside the existing `session_id`. The dynamic flavour
also carries the entry's display `name`. `ssh.disconnect` reads
the session's metadata cache before the entry is freed so the log
line gets `host` + `name` too. Previously you could see "something
connected" but not what host or user - now the audit log answers
the only question that matters during an incident review.

### UI

- New "Add dynamic folder" button in the Connections sidebar header
  (globe icon) next to "New folder" / "New connection". Two
  alternative entry points (empty-area context menu, per-folder
  context menu) stay as they were.
- Dynamic provider picker is now sorted alphabetically: AWS EC2,
  DigitalOcean, Hetzner Cloud, Linode, Proxmox VE, Scaleway, Vultr.

---

## [0.19.0] - passphrase rotation, audit log, encrypted pre-restore, auto-update

### Security

**Master passphrase rotation.** Settings → Vault now has a "Change
master passphrase" form. Re-derives the file key from a fresh
Argon2id salt, re-encrypts every entry under the new key, and
atomically swaps the on-disk file. The vault must be unlocked
first; the old passphrase is independently re-verified against the
file on disk before any mutation so a stale in-memory key can't
silently destroy data. If an auto-unlock sidecar exists it's
refreshed with the new passphrase so subsequent launches keep
working. Existing backups still need the OLD passphrase to restore
- make a fresh backup right after rotating.

**Encrypted pre-restore safety snapshot.** `backup.Restore`
previously wrote a plaintext `store.db` + `vault.enc` into
`backups/pre-restore-<ts>/` so the user could roll back a bad
restore. That left two unencrypted copies of every credential
sitting under 0700 dir perms only. The safety snapshot is now
sealed with the same envelope format as a regular backup, keyed
with the live vault passphrase the user just typed. Recovery is
now identical to restoring any other backup file.

**Local audit log.** New SQLite table `audit_events` records
sensitive operations: vault unlock / lock / init / rotate, backup
create / restore, SSH connect / disconnect, update download /
apply. Settings → Audit log shows the live tail with filter +
CSV export + retention purge. The data never leaves the machine
- useful for "did I really connect to that host yesterday" and
for handing evidence to a compliance review without integrating
a SIEM yet.

### Updates

**One-click install on Windows.** Settings → Updates has a
"Restart and install" button alongside the existing check.
Downloads the new binary into the app's own directory, writes a
small `.cmd` helper that waits for the running exe to release its
file lock (poll-rename, up to 60 s), swaps the binary, and
relaunches. The app quits cleanly so the helper isn't fighting
the OS. On Linux / macOS the rename happens during the download
itself; you just relaunch yourself.

### Tests

Two new test files: `internal/creds/rotate_test.go` (round-trip,
empty-passphrase guard) and `internal/backup/backup_test.go`
(round-trip, wrong-passphrase, AAD tamper rejection, pre-restore
snapshot is encrypted not plaintext SQLite).

---

## [0.18.1] - themes, override block, dynamic multi-select, snippet fixes

### UI

**Three themes, full palette swap.** Settings → Appearance → UI
theme picks one of:

- **Mocha** (default) - Catppuccin Mocha. Same dark theme as
  before, now routed through CSS variables.
- **Latte** - Catppuccin Latte. Light background, dark text. For
  bright rooms / projector demos / anyone tired of dark mode.
- **High contrast** - Mocha with muted text steps and borders
  pushed up for direct-sun readability outdoors.

77 Svelte/TS files were swept to replace hard-coded mocha hex
values with `var(--token)` so the palette swaps cleanly. Two
exceptions stay raw on purpose: `lib/themes.ts` (xterm terminal
colour schemes, picked separately) and `lib/ColorPicker.svelte`
(connection / folder colour-tag preset swatches).

**Checked toggles get a coloured border.** `.toggle:has(input:
checked)` adds an accent border + 6% accent-tint fill so the
state is obvious. Settings radio cards got the same treatment so
checkboxes and radios look consistent across the page.

### Connect flow



**Inline connect error replaces the `wails.localhost says` alert.**
The dynamic-inventory detail pane now surfaces failed connects as a
styled inline error row (same look the regular DetailPane already
had), with a "Show raw error" disclosure and a Clear button. The
WebView2 native alert dialog is gone.

**Per-attempt credential override.** New "Use different credential…"
button in both the regular and dynamic-inventory detail panes.
Picks a credential from the dropdown, the next Connect press uses
it for the target hop only, then resets. Nothing is persisted; the
connection's saved auth_ref is left alone. Jump-hosts in the chain
keep their inherited credentials so a temp override doesn't leak
into a bastion.

**Multi-select on dynamic inventory.** Ctrl-click adds / removes,
Shift-click selects a range across the entries in a single dynamic
folder. The detail pane switches to a bulk view with two actions:
Connect all (opens N terminal tabs in parallel) and Batch exec
(runs one command across the selection, results modal). Batch exec
on the backend now accepts `dyn:<entryId>` synthetic ids and
resolves them through the same folder-inheritance path as
SshConnectDynamic.

**Snippet palette: shortcut, broadcast, navigation.** Ctrl+Shift+P
now actually opens the palette when focus is in a terminal (xterm's
key handler was swallowing the keystroke); the arrow-key navigation
inside the modal stopped working because of an overzealous
`stopPropagation` on the modal-keydown handler, fixed by routing
the navigation events through the local handler before stopping
propagation. Snippet send is now broadcast-aware on the backend -
firing into a session that's in an active broadcast group fans the
snippet body out to every member (SSH or local PTY), matching the
keystroke fan-out behaviour. The palette also switches to the
Terminal view after send so the user sees the result without
having to click the tab themselves.

**Keyboard-shortcut help in the tab toolbar.** New `?` button next
to the broadcast pill opens a modal listing every shortcut and
mouse gesture. Cleaner than burying them in docs. - CI/CD release pipeline + broadcast / terminal fixes

**CI/CD pipeline.** Releases now build through CI: an amd64 and
an arm64 runner build their respective Linux binaries natively,
while Windows amd64/arm64 cross-compile from the amd64 runner
with CGO disabled. A custom Ubuntu 24.04-based image
hosts the Wails + Go + Node toolchain, built per-arch and
combined into a multi-arch manifest. Pre-release tags
(`v0.18.0-test`, `v0.18.0-rc1`) upload artefacts to the
project's GitLab Generic Package Registry for testing without
touching the public release server. Plain semver tags publish
to sshtool.app as before.


**Tab-bar reorder.** Drag a tab onto another tab's label to
re-insert it at that position; cursor X relative to the target
tab's midpoint decides whether the source lands before or after.
A 2px accent bar shows the insertion side while you hover.

**Pane drop zones.** Dragging a tab (or sidebar connection)
over a pane shows left / right / top / bottom drop zones that
split the pane in the chosen direction. The earlier experiment
with a "centre = swap" zone is gone - replacing the session in
place was too easy to trigger accidentally and left users
without a way to recover the old pane.

**Drag-and-drop merge reuses the source session.** Dragging tab
A onto tab B used to do a fresh `ssh connect` for the merged
pane, which threw away whatever was running on A - open htop,
vim, a half-typed pipeline. The DnD path now moves the source
tab's active session into the target split (no disconnect, no
reconnect); side effect: broadcast membership and any session
state survive the gesture for free, because the sessionId is
the same row.

If the source tab had multiple panes (its own split), only the
active pane moves and the others' sessions stay in the pool
without a UI surface. That's a known limitation; if it turns
out to matter the merge can grow to preserve the full split
tree later.

**Local PTY allowed in broadcast.** WSL / local-shell sessions
can now be members of a broadcast group alongside SSH sessions.
The picker modal lists them, and the backend fan-out writes to
both pools. Useful for sweeps like "type `uptime` on three
remote boxes plus my local journal at once".

**Terminal last-row clipping.** Three layered fixes for the
bottom-row clip seen on htop / less at certain window heights:
two-pass fit() with `requestAnimationFrame` in between so the
second pass measures against committed cell geometry; 50ms
debounce on the ResizeObserver so a drag storm collapses to one
resize per pause; explicit row-count probe after fit that sheds
one row when the host has less than ~60% of a cell-height of
remainder (the descenders on the proposed bottom row would have
clipped). The terminal host also gained `overflow: hidden` and
the xterm wrapper got a `max-height: 100%` cap so the canvas
can't bleed past its container while shrinking.

**Settings checkboxes use the accent colour.** Native WebKit /
WebView2 default checkbox rendering on dark themes drew a
near-invisible grey tick on a near-black box. `accent-color` is
now pinned to the accent blue so checked toggles read at a
glance.

**Batch exec results expand by default.** The results modal used
to leave clean-exit hosts collapsed, which forced an N-click
expand pass to see what the command actually printed across the
fleet. New "Expand all" toggle, default on; per-host details can
still be collapsed individually.

---

## [0.17.0] - in-app release notes + arm64 build targets

**In-app release notes.** The "vX.Y.Z available" pill in the status
bar now opens a modal that fetches and renders the release notes
inline instead of pushing the user to the browser. Backed by a new
`/api/notes/{version}` endpoint on the release server. The
"Download" button in the modal still opens the binary URL in the
system browser - auto-update is a separate, larger piece of work.

**arm64 builds.** `scripts/publish-all.sh` now accepts `linux-arm64`
and `windows-arm64` as opt-in platforms. The default invocation
still only builds amd64; arm64 must be requested explicitly:

```
scripts/publish-all.sh windows linux linux-arm64 windows-arm64
```

Both are **untested** - author has no native arm64 hardware to
validate on. Windows-arm64 cross-builds cleanly because CGO is off
on Windows; linux-arm64 requires a one-time `task setup:docker` to
fetch the Wails cross-compile image.

Per-platform binaries are now named with their suffix
(`ssh-tool-linux-amd64`, `ssh-tool-windows-arm64.exe`, …) when
uploaded so multiple platforms coexist in the same release.

---

## [0.16.1] - relax FetchArchiveURL SSRF guard to metadata-IP only

v0.16.0's SSRF guard rejected loopback and RFC1918 alongside cloud
metadata, which broke legitimate use cases: catalog server on a LAN
(192.168.x.y), local dev catalog on 127.0.0.1. In a single-user
desktop app the attacker needs the user to paste a URL or click an
ssh-tool:// link - most internal targets are things the user is
actively asking for. Cloud metadata (169.254.169.254, fd00:ec2::254)
is the one IP the user would never knowingly fetch and an attacker
can't otherwise reach.

Guard now blocks only those two metadata IPs.

---

## [0.16.0] - security batch (audit-driven)

Multi-agent security audit covering vault crypto, SSH/opkssh paths,
and the IPC surface. Fixes ranked **Critical** and **High** are in
this release; remaining Mediums tracked for follow-up.

**Critical**

- **Host-key algorithm downgrade closed.** `known_hosts` previously
  keyed on `(host, port, key_type)` so an active MITM serving a fresh
  RSA host key after the user trusted an ed25519 key landed as an
  ordinary "unknown host" prompt instead of "CHANGED". The schema
  collapses to one row per `(host, port)`; on connect we now pin
  `HostKeyAlgorithms` to the stored algo so the SSH handshake aborts
  if the remote tries to serve any other type. Migration 12 dedupes
  legacy multi-algo rows (newest wins).
- **`SshLaunchInSystemTerminal` command injection closed.** The
  Windows / macOS / Linux paths each interpolated `hostname` and
  `username` into a shell string, so a hostname like
  `evil.example;calc.exe` (e.g. imported from a malicious RDM JSON)
  ran code locally on click. Each platform now receives a real argv:
  `wt.exe new-tab -- cmd /k ssh …` on Windows, `osascript` with POSIX
  single-quote escaping inside the AppleScript literal on macOS,
  `bash -c` with the same shellJoinPosix on Linux.
- **SFTP DownloadDir path traversal closed.** A hostile remote
  feeding `..`/absolute paths through Walk could write outside the
  user-picked local root (e.g. into `~/.ssh/authorized_keys`).
  Joined paths are now Clean'd and bounded against the canonical
  root with a separator-aware prefix check.

**High**

- **HostKeyCallback no longer fail-opens on DB error.** A transient
  SQLite error (busy lock, disk full) previously caused the callback
  to return nil - silently accepting any host key. It now returns
  the error and aborts the connect.
- **Backup envelope authenticates its header.** v1 sealed the JSON
  envelope with nil AAD, leaving `magic`, `salt`, `nonce`, and the
  Argon2 parameters tamperable. A flipped `m=1<<31` would OOM the
  process on Restore. v2 binds the full header as AEAD additional
  data and sanity-bounds the KDF params before deriving. v1 files
  still decrypt for backward compatibility (re-create them under v2
  by running a fresh backup).
- **opkssh email redacted from logs.** Cert ValidPrincipals (which
  for opkssh is the user's OIDC email) was written cleartext to the
  desktop log on every connect and every cert refresh. Logs now show
  only the count.
- **FetchArchiveURL SSRF closed.** Catalog bundle fetches now refuse
  loopback, link-local, RFC1918, ULA, multicast, unspecified, and
  the cloud-metadata IP. Check runs in `net.Dialer.Control` on the
  actually-connected peer so DNS rebinding can't slip a public name
  past resolution.

**Notes**

- Schema migration 12 runs automatically on first launch.
- Existing v1 backups continue to decrypt; new backups are v2 and
  cannot be opened by older builds.
- Per-(host, port) known_hosts dedup keeps the newest row; if you
  see a CHANGED-key prompt for a host you trust, verify the
  fingerprint against the server before accepting.

---

## [0.15.2] - auto-close tab on user-initiated signal exits

`closeOnCleanExit` now also fires for exit codes 130 (SIGINT) and 143
(SIGTERM), not just 0. Background: typical "Ctrl+C then Ctrl+D"
sequence in bash exits the shell with status 130 (last command was
the SIGINT), which is still a user-initiated end - same intent as
`exit 0`, the tab should close. Real failures (`exit 1`, segfaults,
network drops) still keep the tab open.

---

## [0.15.1] - terminal: optional WebGL-renderer toggle

New Settings → Terminal toggle: **Disable WebGL renderer (use canvas
fallback)**. Workaround for sluggish keystroke echo seen on Linux
WebKit builds where the WebGL pipeline ends up on software GL
(`LIBGL_ALWAYS_SOFTWARE=1`). xterm's canvas renderer is often faster
in that setup.

Default off. Takes effect on newly-opened terminal tabs (existing
tabs keep whatever renderer they were created with - reopen to
apply).

---

## [0.15.0] - five new dynamic inventory providers

Dynamic folders now speak DigitalOcean, Linode (Akamai), Vultr,
Scaleway, and AWS EC2 in addition to Proxmox and Hetzner. All reuse
the existing `api_token` credential shape - for AWS EC2 the
credential's `token_id` field doubles as the access key, the secret
holds the secret access key. Scaleway and AWS EC2 also need a
zone / region in the folder config (one folder per zone/region;
the APIs scope listings).

SigV4 is implemented inline for AWS rather than pulling
`aws-sdk-go-v2` - one endpoint (`DescribeInstances`) doesn't justify
that surface area.

The dynamic-folder editor learned a generic cloud-token form covering
all providers except Proxmox, with per-provider hostname-source
vocabularies (e.g. AWS adds "Public DNS", Linode/Vultr use "label"
where Hetzner/DO/Scaleway use "name") and per-provider token hints
pointing at the right control-panel page.

**Untested across providers** - the author doesn't have accounts at
any of the five. Feedback / bug reports welcome on any that misbehave.

---

## [0.14.0] - daily auto-backup

A background scheduler kicks off a backup at start and then hourly,
gated on "at least N hours since the last auto-backup file" (default
24h). Passphrase is recovered from the machine-bound auto-unlock
sidecar - if it isn't set up, the run is silently skipped so the
feature doesn't pester users who keep the vault locked across
restarts.

Auto-backups land in the same `backups/` directory as manual ones
but use a distinct `ssh-tool-auto-<ts>` prefix so pruning can leave
manual snapshots alone. After each successful run the pruner trims
auto-backups and `pre-restore-*` safety snapshots down to "Keep last
N" (default 7, max 365); manual backups never auto-delete.

Settings -> Backup & restore got an "Automatic daily backup" toggle
and a "Keep last N" number input. Changes flow through `SetConfig`
and the scheduler swaps its atomic config pointer without restart.

---

## [0.13.0] - encrypted backup & restore

A new Settings -> Backup & restore tab takes an encrypted snapshot of
the SQLite store and the vault file with one click. The bundle lands
in <DataDir>/backups/, sealed with the user's vault master passphrase
(Argon2id 64 MiB / XChaCha20-Poly1305). The database is captured via
SQLite VACUUM INTO, so the snapshot is consistent even mid-write.

Restore is two-phase to work around the fact that SQLite holds the
live store.db open on Windows: the chosen backup is decrypted,
verified against its embedded SHA-256 checksums, snapshotted into
backups/pre-restore-<timestamp>/ as a safety undo, then staged in
<DataDir>/pending-restore/. The next app start applies the swap
before opening the database, drops stale WAL/SHM, and invalidates
the auto-unlock sidecar. The UI tells the user to quit and reopen.

Backups don't auto-rotate yet; manual delete from the list works.
Scheduled backups + rotation will come in a follow-up.

The passphrase prompt grew a password-masked mode along the way
(used by Create and Restore here, but available to other callers).

---

## [0.12.8] - vault: lock actually locks

The vault had a silent third storage layer alongside the in-memory
mirror and the encrypted file vault: the OS keychain (Windows
Credential Manager, macOS Keychain, Linux secret service). Every
credential secret was mirrored into it on save and read back as a
fallback on lookup. Because those OS stores stay unlocked for the
entire user login session, a "locked" vault still leaked every
secret on the next Get(). The Lock button and the idle auto-lock
looked like they were working while actually doing nothing.

This release removes the keychain entirely. The encrypted file vault
plus the master passphrase (typed or recovered from the machine-
bound sidecar at startup) is the only persistence path. Lock now
also wipes the in-memory plaintext cache, so Get returns nothing
until a real unlock. Saving a secret while the vault is locked is
no longer accepted - previously it would land only in memory, vanish
on the next restart, and silently break the user's expectation that
saved means persisted.

A one-shot migration runs once at startup to delete legacy keyring
entries under the old service name. Credentials whose secrets only
ever lived in the keyring (e.g. tokens saved while the vault was
locked under an earlier version) will need to be re-entered once.

Frontend: after a lock - manual or via the idle auto-lock - the
sidecar auto-unlock is suppressed for that re-prompt so the
passphrase modal actually appears instead of being bypassed in the
same tick. Subsequent app starts still auto-unlock as before.

---

## [0.12.7] - redock: bring back local PTY sessions

Companion to v0.12.6. Re-docking a detached window worked for SSH
tabs but a local terminal tab evaporated: the main window's
`window_redock` handler walked `SshActiveSessions` only, so when
the matched session id was a local PTY, the loop skipped it and
the user ended up with the detached window closed but no tab in
the main window.

Handler now also walks `LocalShellList` and re-adds those
sessions to both stores with `kind: "local"`.

---

## [0.12.6] - detach: recover local PTY sessions too

The detached-window recovery loop only walked `SshActiveSessions`,
so tearing off a local terminal tab landed in a new window with
the tab strip rendered (session id visible) but no xterm canvas:
Terminal.svelte saw no entry in `sessions.tabs`, `isLocal()`
defaulted to false, and the SSH IPCs it tried for write/resize/
scrollback went nowhere.

DetachedWindow.svelte now also fetches `LocalShellList` and
adds each matching local session to both `sessions` and
`paneTabs` with `kind: "local"`, so Terminal.svelte routes
through `local_shell_*` IPCs.

---

## [0.12.5] - detached window: don't auto-close before tabs arrive

DetachedWindow.svelte had an auto-close $effect that fires when
`paneTabs.tabs.length` drops to zero (intentional for the Ctrl+D
session-cleanup path). Trouble was the same effect ran during the
window's first paint while sessions were still being recovered -
if recovery finished with zero matching tabs (e.g. the URL's
`?sessions=` list was empty or stale) the window slammed shut a
frame after open. Added a `hadTabs` latch so the auto-close only
arms after at least one tab has appeared.

Also defers wiring the WindowClosing hook on the detached
WebviewWindow until 500ms after creation, in case the Wails v3
alpha runtime fires a phantom WindowClosing during open on the
WebView2 build - would have torn down the freshly-transferred
sessions.

---

## [0.12.4] - single-instance hand-off scoped to deep links

v0.12.2 made every secondary launch hand off to the primary, which
broke detached terminal windows: Wails v3 spawns a child process
per detach and that process was exiting instantly because the
hand-off intercepted the launch. Now the single-instance code
only fires when this launch's argv actually carries an
`ssh-tool://…` URI or `--import-url=…` flag. Plain launches
(including Wails detach children) take the normal startup path.

---

## [0.12.3] - import: skip leading # comments

The catalog's multi-entry bundle prepends `# catalog-bundle …`
comment lines. ssh-tool's importer used to fail JSON detection
on those because it took the first character as the format
signal. New `skipLeadingComments` walks past every `#` line plus
surrounding whitespace before the JSON/TOML discriminator runs.
The JSON branch also reads the cleaned tail (encoding/json
doesn't tolerate the comments either); TOML keeps the original.

---

## [0.12.2] - single-instance handoff

Companion to v0.12.1. Two issues from real-world deep-link use:

### Single instance

Launching ssh-tool while it's already running used to spin up a
fresh process - second window, fresh tab pool, the deep link
landing in the new instance instead of the one the user already
has open. Now the second process detects the primary via a
loopback TCP listener (port persisted in `DataDir/instance.lock`),
hands off its argv + exits. The primary re-emits
`deep_link_import` and refocuses its window so the catalog
"Open in ssh-tool" click feels instant on subsequent uses.

Falls back to "act as the primary" if the lock file is stale
(port unreachable) so a hard-killed previous run doesn't trap
fresh launches forever.

Loopback-only, no auth on the wire - we trust anything that can
already write to `DataDir/`.

### Deep-link handoff

`startInstanceServer` runs alongside the cold-start dispatcher
so the same `parseDeepLinkArg` codepath fires either way: the
`deep_link_import` event lands in App.svelte with a 200ms delay
(vs 1200ms on cold start) and Settings → Import archive picks
it up via the existing deepLink store.

---

## [0.12.1] - register ssh-tool:// URL handler

Companion to v0.12.0. The deep-link feature only works if the OS
knows where to launch when a browser hits `ssh-tool://…` - and
nothing previously wrote that association.

### Features

- **`Register handler` button** in Settings → Import archive.
  Calls a new RegisterURLScheme IPC that writes the per-user OS
  registration:
  - Windows: `HKCU\Software\Classes\ssh-tool\…` keys pointing at
    the current exe.
  - Linux: `~/.local/share/applications/ssh-tool-url.desktop` +
    `xdg-mime default x-scheme-handler/ssh-tool`.
  - macOS: returns "not supported" - bundling the .app with the
    proper `CFBundleURLTypes` is the right way; runtime
    registration via private LaunchServices APIs would be fragile.
- **Status row** above the URL fetcher shows whether the handler
  is registered and, if so, the exact launch command it'll use.
- No admin elevation on Windows; no sudo on Linux.

After registering once, clicking "Open in ssh-tool" in the catalog
launches this app with the bundle URL pre-filled and the dry-run
preview ready.

---

## [0.12.0] - deep-link import from ssh-tool-catalog

### Features

- **`ssh-tool://import?source=URL` deep link.** When ssh-tool is
  launched with a deep-link arg (either the URI form via an OS
  protocol handler, or `--import-url=URL` via the command line),
  the app routes to Settings → Import archive, pre-fills the URL
  field, and fetches the archive automatically. The catalog gets
  a new "Open in ssh-tool" button per entry that fires this URL
  via a hidden iframe - works in Chrome / Firefox / Edge once the
  scheme is registered locally.
- **Import from URL** added to Settings → Import archive. The URL
  field sits above the archive textarea, with a Fetch button that
  hits the catalog's `/api/bundle?ids=…` endpoint (or any
  http(s) URL returning an archive payload). Fetched content
  lands in the textarea so dry-run / conflict mode still apply.
- New `FetchArchiveURL` IPC backs this: 20-second timeout, 10 MiB
  body cap, http(s)-only scheme guard. Server-side fetch sidesteps
  WebView CORS for catalog URLs that don't add CORS headers.

### Notes for protocol handler registration

Windows / macOS / Linux all need a one-time OS-level association
between `ssh-tool://` and the executable. The packaging step that
emits installers is the natural place to wire that up - until
then, the `--import-url=…` CLI flag works as the always-available
fallback.

---

## [0.11.0] - export port forwards + SOCKS bookmarks

### Features

- **Port forwards travel with the archive** now. Previously
  `Export folder → TOML/JSON` shipped only folders, connections,
  and credentials. The receiving ssh-tool re-created hosts but
  every forward + every SOCKS bookmark had to be rebuilt by hand
  - the most painful part of any cross-machine setup, since the
  bookmarks are typically internal URLs you'd never remember.
- Archive `Archive` struct gets a `forwards[]` block. Each entry
  carries kind / local addr+port / remote host+port / auto_start
  / description / bookmarks[]. SOCKS5 dynamic forwards round-trip
  with their full bookmark list inline.
- Importer reads `forwards[]` and recreates the rows under the
  newly-imported (or matched-existing) parent connection. Bookmark
  array applied via `SetPortForwardBookmarks` once the forward row
  exists. `ImportSummary` grows a `forwards_created` count.

### Notes for sharing via catalog

The companion catalog service (`ssh-tool-catalog`) detects the new
`forwards[]` block when you upload an archive and surfaces a small
chip on the entry card: `3 fwd · 5🔖`. Older archives without the
field are still accepted as-is.

---

## [0.10.0] - editable API token credentials

### Features

- **API token credentials are now fully editable** in the
  Credential detail pane. Previously only the metadata
  (name / hint / default username / icon) could be changed and
  the secret was write-once. Now:
  - **Token ID** field - for providers that use one
    (Proxmox: `user@realm!tokenid`). Hetzner Cloud leaves it
    blank.
  - **New token secret** field - type a new value to rotate;
    leave empty to keep the current one.
  - **Show token secret** button reveals the current secret in
    a read-only box (auto-hides after 30s), same UX as
    passwords and private keys.
  - "Save changes" is enabled when either field has a change;
    saving updates both in one call and bumps
    `last_rotated_at` when the secret moves.

### Backend

- New `CredentialsRotateAPIToken(id, token_id?, new_secret)`
  IPC + `creds.Service.RotateAPIToken` implementation. The
  token id passes through `UpdateCredential` (config map); the
  secret goes through the standard vault put + history append.

---

## [0.9.0] - dynamic entry detail pane + chevron fix

### Features

- **Click a dynamic entry, get the info ploča.** Previously a
  click on a Proxmox VM / LXC or a Hetzner server in the tree
  did nothing - only double-click connected. Now a single click
  selects the entry and renders a read-only DetailPane:
  - Header with name, status pill, provider chip, "from
    {folder}" breadcrumb.
  - Action buttons: Connect (with stopped-VM confirm),
    Copy host, Refresh inventory.
  - Facts grid with name, hostname, kind, plus provider-
    specific fields. Proxmox: resource type, hosting node,
    VMID, vCPUs, memory, disk, uptime. Hetzner: server id,
    server type, datacenter, image, public IPv4 / IPv6,
    private IPv4, created.
  - Tags / labels row.
  - Live load bars (CPU / Memory / Disk) for Proxmox, colour-
    coded by usage. Hetzner doesn't expose live load on the
    /servers endpoint, so the section is hidden there.
  - Collapsible "Raw provider payload" with the JSON the
    provider returned, for everything not covered above.

- **Proxmox payload widened.** The Proxmox provider now keeps
  `maxcpu / maxmem / maxdisk / cpu / mem / disk / uptime` from
  `/cluster/resources`, so the detail pane can show real numbers
  without an extra round-trip.

### Fixes

- **Chevron now appears on dynamic folders.** The tree was
  computing `hasChildren` only from manual children (folders +
  connections), so a dynamic folder with 50 entries but no
  manual rows lost its `▸ / ▾` arrow - you could expand it via
  double-click, but there was no visual hint anything was
  there. Now dynamic entry count (or the not-yet-loaded state)
  counts as having children too.

### Tech

- `DynamicEntry.Raw` switched from `[]byte` to
  `json.RawMessage` so the JSON IPC layer surfaces it as a
  parsed object on the frontend instead of base64.
- New `Selection` kind: `dynamicEntry` with
  `{ folderId, entryId }`. ViewStore clears it when switching
  to the Credentials tab.

---

## [0.8.1] - dynamic folder UX: optional token id + visual accent

### Fixes

- Inline "+ New token" form inside the dynamic-folder editor
  refused to save without a token id, but Hetzner Cloud tokens
  don't have one. Made the id optional (the standalone
  Credentials → New flow already accepted it as optional).

### UX

- **Dynamic folders look different** in the tree now:
  - Globe icon instead of folder.
  - Folder name + icon tinted teal so they stand out from
    regular folders at a glance.
  - Provider pill (`proxmox` / `hetzner`) sits inline next to
    the name.
  - A red `!` dot appears when the last refresh errored -
    hover for the message.
  - Tooltip on the name shows provider + "refreshed Nm ago"
    + last error if any.
  - Child count badge counts the cached dynamic entries
    instead of (empty) manual children.

---

## [0.8.0] - Hetzner Cloud dynamic inventory

### New

- **Hetzner Cloud provider** for dynamic inventory. Pick
  "Hetzner Cloud" in the provider dropdown when creating a
  dynamic folder; supply a Cloud Console API token (any
  permission level - read is enough for inventory). Pulls
  every server (paginated `GET /v1/servers`), maps them as
  guests, and respects the same hide-stopped + label
  whitelist/blacklist filters as the Proxmox provider.
- **Hostname source picker** (Hetzner specific): Cloud
  doesn't auto-DNS, so pick whether to connect by server
  name (relying on your own DNS), public IPv4, or first
  private-network IPv4.
- Labels arrive as `key=value` tag strings, so the whitelist /
  blacklist match them literally - `env=prod` and so on.

---

## [0.7.5] - info.json mutated tree, fixed via generated copy

### Fixes

- The Win-version-injection landed in v0.7.4 rewrote
  `build/windows/info.json` in place every build, so the next
  build always saw a dirty tree and stamped `-dirty` into the
  binary version (visible especially in the Linux build, which
  ran second in the publish-all chain). Switched to writing
  `build/windows/info.generated.json` (gitignored) next to the
  template and pointing wails3 syso at the generated copy.
  Source `info.json` stays as the canonical template.

---

## [0.7.4] - Linux binaries + correct Win .exe version metadata

### Fixes

- The Windows `.exe` Properties dialog reported version `0.1.0.0`
  on every build because `build/windows/info.json` hard-codes the
  template default and Wails embeds it as-is into the
  `VERSIONINFO` resource. The build chain now rewrites
  `file_version` + `ProductVersion` from `git describe` right
  before `wails3 generate syso` runs, so the Properties dialog
  matches the actual release.

### New

- **Linux amd64 build + publish path.** `task linux:build`
  produces `bin/ssh-tool`; `scripts/publish-all.sh` builds and
  uploads every platform in one go (Windows + Linux today;
  darwin scaffolded but not enabled by default). The release
  server's `/api/latest` now serves a `linux-amd64` asset
  alongside `windows-amd64`, so the in-app update check picks
  the matching binary per host.

---

## [0.7.3] - search reaches dynamic-inventory entries

### Fixes

- **Ctrl+K palette** now indexes every cached entry of every
  dynamic folder alongside regular connections + folders. Pre-
  fetches uncached folders when the palette opens so a search
  hits VMs in dynamic folders the user hasn't expanded yet.
  Selecting a dynamic entry goes through `SshConnectDynamic`;
  stopped guests still get the "connect anyway?" confirm.
- **Sidebar quick filter** now walks dynamic entries during
  `folderHasMatch`, so a dynamic folder auto-expands and
  surfaces matching VMs when the filter narrows. First
  keystroke of the filter eagerly pulls entries for all
  dynamic folders that haven't been opened yet, so the search
  isn't stuck on an empty cache.

---

## [0.7.2] - API token kind in the Credentials view

### Fixes

- Credentials → New… didn't list the new `api_token` kind, so
  the only way to create one was the inline "+ New" in the
  dynamic-folder editor. Added the option to the kind dropdown
  in CredentialCreate plus an icon (`globe`) in the tree.

---

## [0.7.1] - dynamic inventory polish: token-as-credential, hide-stopped

### New

- **API tokens live in the credentials vault.** A new credential
  kind `api_token` stores `{ token_id, secret }` with the secret
  in the vault. The dynamic-folder editor binds to a credential
  by reference (`api_token_credential_id`) instead of holding the
  secret inline. Side effects:
  - Same token can back multiple dynamic folders.
  - Secret rotation goes through Credentials → that token -
    nothing to re-enter in the dynamic-folder editor on every
    save.
  - On-disk dynamic_folders config no longer carries any secret
    material.
  - Editor has a "+ New" inline form so first-time setup is
    one screen.
- **Hide stopped guests** toggle in the dynamic-folder editor.
  Server-side filter - stopped guests are dropped from the cache
  entirely when set, freeing the tree from clutter on
  short-lived-VM clusters. Hosts are always kept (their
  "online"/"unknown" status is uninformative for this filter).
- **Stopped guests remain searchable** when the hide toggle is
  off: the name filter walks all cached entries before bucketing,
  so a query matches greyed-out stopped rows too.

### Internals

- Manager.resolveSecrets() inlines the resolved secret into a
  copy of the provider config just before Fetch. Providers stay
  unaware of the credential-reference indirection.
- New CreateCredential kind in creds.Service (`createAPIToken`).

---

## [0.7.0] - dynamic inventory (Proxmox)

### New

- **Dynamic inventory folders**: folders whose children are pulled
  from an external source instead of stored by the user. Tree
  right-click → **New dynamic folder…** or the empty-area menu's
  third option opens the editor. Children render under the same
  inherit cascade as regular folders, so the credential / port /
  jump host you set on the folder apply to every VM listed under it.
- **Proxmox VE provider**:
  - Single GET to `/api2/json/cluster/resources` per refresh -
    one call covers every VM, LXC, and node from the whole
    cluster. Works through a load balancer (no per-node
    failover logic needed).
  - PVE API token authentication
    (`user@realm!tokenid` + secret).
  - Optional self-signed TLS skip.
  - Include hosts (PVE nodes), guests (qemu + LXC), or both.
  - Tag whitelist + blacklist filters.
- **Hosts / Guests pseudo-sub-folders** under a dynamic folder
  group entries by kind so the tree stays readable on clusters
  with 100+ VMs.
- **Stopped-guest UX**: rendered greyed out with a "stopped"
  badge; a connect attempt prompts "Connect anyway?" since the
  VM may still be reachable on another address.
- **Refresh model**: per-folder configurable timer (default 5
  min, 0 disables) + **Refresh now** right-click action + lazy
  load on first expand. Errors surface in the folder editor's
  info panel; the previous good entry list stays visible
  during transient outages.
- **DNS-based hostnames**: VM `name` is used directly as the
  hostname (matches the user's setup where every VM/LXC has an
  FQDN A-record).

### Internals

- New `internal/inventory` package: `Provider` interface,
  `Filter` helper, `Manager` (timer + cache orchestration),
  Proxmox provider implementation. Roll-own HTTP client, no
  external dep.
- Migration 11: `dynamic_folders` + `dynamic_entries` tables.
  Folder row lives in the regular `folders` table so inherit
  cascade keeps working; the dynamic side data is a JOIN on
  `folder_id`.
- New IPCs: `DynamicFolderCreate / Update / Get`,
  `DynamicFoldersList`, `DynamicFolderRefreshNow`,
  `DynamicEntriesList`, `SshConnectDynamic`. The connect path
  constructs a synthetic `store.Connection` in memory and
  feeds it through the standard resolver + SSH layer - no
  persistent connection row.

---

## [0.6.3] - reproducible build + missing v0.6.1 release note

### Fixes

- `go mod tidy` was wired as a parallel dep of `generate:bindings`
  in the Wails Taskfile. Tidy walks the whole module tree
  including `frontend/`, racing against the concurrent
  `npm install` that adds/removes platform-specific
  `node_modules/` folders (fsevents, rollup-darwin, etc.). Every
  `task windows:build` invocation hit the race and either failed
  outright or stamped `-dirty` into the binary version. Dropped
  tidy from the build chain - run it manually when `go.mod`
  changes.
- v0.6.1 had no dedicated changelog hunk because the publish
  script extracts `## [vX.Y.Z]` by exact version match. Backfilled
  one (it was a re-tag of v0.6.0 after a clean `go mod tidy`).

---

## [0.6.2] - hide copy host/user/pass on local panes

### Fixes

- Local-shell pane toolbar still showed the copy host / username
  / password / ssh command buttons even though there's no
  remote to copy from. Hidden alongside the other SSH-only
  groups so local tabs only render the layout controls.

---

## [0.6.1] - build fix re-tag of 0.6.0

### Internals

- v0.6.0 tag pointed at a commit whose `go.mod` had `go-pty` in
  the `require ... // indirect` block from when it was a
  transitive dep through the wrong import path. The build chain
  fixed it via `go mod tidy` which marked the tree dirty and
  injected `v0.6.0-dirty` into the binary. v0.6.1 is the same
  feature set with `go.mod` already tidied so the build is
  reproducible from the tag.

---

## [0.6.0] - in-app local shell tabs

### New

- **Local shells as in-app tabs.** Opens a real PTY subprocess
  (bash / zsh / sh on Unix, WSL / PowerShell / cmd on Windows)
  and renders it through the same xterm pane as SSH sessions -
  scrollback, search, copy/paste, themes, fonts, splits all
  inherit unchanged. The split button on the top bar (Local
  shell + chevron) opens the default shell or pops a dropdown
  with platform-specific options. The old "Native terminal"
  external-window flow is still available at the bottom of the
  dropdown.
- Local sessions survive UI reload the same way SSH sessions
  do - the PTY lives in the backend pool, the tab repopulates
  on next mount via the new LocalShellList IPC.
- Per-platform shell auto-pick: respects `$SHELL` on Unix
  (falls back to bash on Linux, zsh on macOS); on Windows
  prefers WSL when installed, then PowerShell, then cmd.

### Changes

- Pane toolbar hides SFTP / tcpdump / HTTP / broadcast /
  reconnect buttons on local-shell panes - none of them make
  sense without an SSH channel underneath.

### Internals

- New `internal/local` package wraps
  `github.com/aymanbagabas/go-pty` for cross-platform PTY
  spawn + resize + scrollback. Mirrors the SSH-side
  `Pool` + `Session` + `scrollbackBuf` shape so the IPC layer
  can treat both kinds the same.
- New IPCs: `LocalShellOpen`, `LocalShellWrite`,
  `LocalShellResize`, `LocalShellDisconnect`,
  `LocalShellGetScrollback`, `LocalShellList`. Re-uses the
  existing `pty_output:<sessionID>` event channel so the xterm
  component needed only a tiny dispatch helper to pick the
  right write/resize/scrollback IPC per session kind.

---

## [0.5.5] - WSL as external terminal option

### New

- **WSL (default distro)** added as a fourth external-terminal
  choice on Windows. Native terminal button opens `wsl.exe`
  (preferring Windows Terminal as the host); Open in external
  terminal connection action wraps the resolved
  `ssh user@host -p … -J …` in
  `wsl.exe -e bash -lc "ssh …; exec bash"` so SSH uses the WSL
  distro's OpenSSH client, `~/.ssh/config`, and `known_hosts`.
  Useful when your WSL side already has SSH keys, agent,
  jumphosts, and identities the Windows OpenSSH client doesn't.
- macOS / Linux native terminal launchers were already correct
  for the OS default; the WSL choice has no effect there.

---

## [0.5.4] - opkssh credential exposes all config fields

### New

- **Edit provider hint, max cert age, and refresh threshold** on
  the credential detail panel for opkssh credentials. Previously
  only the provider YAML + key basename were editable; the
  other knobs were locked in at create time. Each input gets a
  short hint explaining what it does and the default.

---

## [0.5.3] - Updates moved to its own Settings section

### Fixes

- Update check setting lived under Settings → Connection, which
  was the wrong home - it's an app-level toggle, not a
  connect-time tunable. Promoted it to a dedicated **Updates**
  section under a new **App** group in the side nav.

---

## [0.5.2] - UI font size actually resizes, Appearance toggles styled

### Fixes

- **UI font size buttons did nothing.** App.svelte had a
  hardcoded `font-size: 14px` on html/body via `:global()` which
  beat the `var(--ui-font-size)` declaration that the setter in
  appPrefs flips on :root. Switched to
  `font-size: var(--ui-font-size, 13px)` so changes flow through.
- **UI font size editor**: bare `<input type="number">` replaced
  with `-` / `+` / Reset buttons. The input + onblur path was
  unreliable (stale parseInt could push NaN past the clamp and
  the apply() call silently dropped). Hardened setBaseFontSize
  to reject non-finite values, round, and re-apply even on
  no-op so reload edges still push the CSS var.
- **Appearance toggles** (color tag as row background, emphasise
  active session row, tab uptime timer) were bare checkbox
  labels - looked nothing like the bordered card checkboxes
  used for tray / external terminal / update check elsewhere
  in Settings. Converted to the same `.check-cards` fieldset
  so checked state shows the blue border + tinted background.

---

## [0.5.1] - update check, type-to-search, PS/cmd console fix

### New

- **Auto update check.** The app polls
  `https://sshtool.app/api/latest` 5 s after launch and then
  every 6 hours. A green "↑ vX.Y.Z available" pill appears in
  the status bar when a newer release is out; click opens the
  changelog. Default on, opt-out under Settings → Connection →
  Updates. With the toggle off no HTTP request leaves the app.
- **Type-to-search in the tree.** With the connections tree
  focused, hit any printable character and focus jumps to the
  search input, with the keystroke preserved (no first-char
  loss). Modifier-prefixed shortcuts (Ctrl+C copy, Cmd+A, etc.)
  are skipped so existing keybindings keep working.
- **Search row promoted to the top** of the sidebar, above
  Quick access and Tag filter. It's the most-used entry point.
- **Escape clears the filter** from anywhere in the tree - not
  just while focus is in the search input. Useful after
  ArrowDown / Enter moves focus into a row.
- **`scripts/publish-release.sh`** ships a binary to the
  release server: pulls version from `git describe
  --exact-match`, computes sha256 locally, extracts the
  matching CHANGELOG hunk, posts a multipart form with the
  bearer token from `$RELEASE_TOKEN` or
  `~/.config/ssh-tool/release-token`.

### Fixes

- **PowerShell / cmd external terminal launches no longer flash
  and disappear.** A GUI-subsystem process spawning shells
  directly leaves the child with no console host. Wrapped both
  the Native terminal button and the Open in external terminal
  connection action in `cmd /c start "" <shell>` so Windows
  allocates a new console and detaches the child cleanly.
  Windows Terminal was unaffected (ships its own conhost).

---

## [0.5.0] - folder export, target-folder import, native terminal

### New

- **Export whole folder subtrees.** Tree right-click on a folder
  has an "Export folder…" option that bundles every connection
  under it (recursively, nested structure preserved). Drives the
  same archive format as the connection-only export, so the
  import side hasn't changed.
- **Strip toggles in the export modal.** Tick to drop notes,
  tags, color tags, or convert dangling credential overrides to
  inherit (so shared exports don't carry broken `auth_ref`s).
  The preview regenerates reactively when you flip any toggle.
- **Import into a specific folder.** Settings → Import archive
  gains an "Import into" picker. Root folders / root connections
  from the archive land under the chosen folder; the archive's
  internal structure is preserved relative to that root.
- **Native terminal button** in the top tab bar opens a fresh
  local OS shell (no SSH attached). Windows respects the new
  preference; macOS opens Terminal.app; Linux uses
  `$TERMINAL` first, then a fallback list
  (`x-terminal-emulator`, gnome-terminal, konsole, xfce4-terminal,
  alacritty, kitty, foot, xterm).
- **Open connection in external terminal.** Connection right-click
  spawns the same external terminal but runs
  `ssh user@host` with the resolved port (`-p`) and jump-host
  chain (`-J user@bastion:port,…`).
- **External terminal preference** under Settings → Connection →
  External terminal. Radio cards: Windows Terminal (`wt.exe`,
  falls back to PowerShell), PowerShell (`-NoExit`), or Command
  Prompt (`/k`). Only matters on Windows - Linux/macOS pick
  their default.

---

## [0.4.0] - tray, warn-before-quit, tree filter, Delete/Ctrl+S

### New

- **Live name filter above the connections tree.** Search input
  filters by connection name OR hostname (case-insensitive
  substring). Folders auto-expand while the filter is active so
  matches don't hide under collapsed parents. Sits alongside the
  existing Ctrl+K quick palette - palette is fuzzy-fire-and-
  connect; this one narrows the tree so you can browse / select /
  right-click / edit as usual.
- **Search button in the top tab bar** with a `Ctrl+K` hint chip,
  for discoverability of the quick palette.
- **Delete key** removes the selected connection / folder /
  credential. Confirm modal lists exactly what will be deleted
  and auto-focuses the danger button so Enter confirms.
- **Ctrl+S saves** in the connection / folder editor. A green
  "✓ Saved" pill flashes briefly next to the Save button.
- **Right-click on empty area of the tree** offers New connection
  / New folder, matching the row-level menus.
- **Warn before quit when SSH sessions are alive.** Closing the
  window with at least one live session pops a confirm modal
  ("N active SSH session(s) will be disconnected"). Routed
  through a Wails hook on the main window so it actually blocks
  the close - registering it as a normal listener raced the
  default close handler.
- **Minimise to tray + close to tray** (split toggles under
  Settings → Connection → Window). Minimise hides the window
  when the user clicks the OS minimise button; close hides when
  they click X. SSH sessions and forwards keep running in the
  background. Tray icon (uses `build/windows/icon.ico`) has a
  Show window / Quit menu and toggles the window on click.

### Fixes

- **Multi-select visual for root-level connections.** Rows at the
  root of the tree only highlighted the selection anchor - they
  read from `selection.current` directly instead of going
  through `isConnectionSelected`. Now matches nested rows under
  folders.
- **Quick palette surfaces connect failures.** The palette
  swallowed errors silently before; failures now log + show an
  alert with the message.

### Removed

- **Status-bar "lock vault" button.** The pill click triggered
  `VaultLock(false)`, but the machine-bound sidecar re-unlocked
  the vault on the very next frame - VaultGate flashed and
  disappeared without locking anything. Hidden until the
  lock-vs-sidecar semantics are reworked; backlog entry tracks
  it.

---

## [0.3.3] - strip DECRQM to dodge xterm parser crash

### Bug fixes

- **vim still crashed after the v0.3.2 xterm bump** - the bug
  isn't fixed in 6.1.0-beta.220 either, and the throw fires from
  an async parser callback so try/catch around `term.write` can't
  catch it. Strip DECRQM (`CSI ? … $ p`) and DECRPM (`… $ y`)
  sequences from the byte stream before write. The remote uses
  these as feature probes; dropping them just means the remote
  falls back to defaults - same effect as the remote not getting
  a reply. The URL-in-file detail was a coincidence: vim emits
  the probe regardless of file content.

---

## [0.3.2] - vim crash with URLs, Ctrl-click to open links

### Bug fixes

- **vim crashed when opening files with URLs** in them.
  `Uncaught ReferenceError: s is not defined at requestMode` -
  upstream xterm 6.0.0 has an open bug in its DECRQM (request mode)
  handler that fires when the WebLinks addon is loaded and the
  buffer contains link-shaped text. Bumped `@xterm/xterm` to
  `6.1.0-beta.220` plus matching addons. Also wrapped every
  `term.write()` call in a try/catch so a single bad VT sequence
  can't poison subsequent output - a stray parser throw now lands
  in `console.warn` and the next chunk renders cleanly.
- **Plain click on URL no longer opens browser** - WebLinks addon
  now requires Ctrl (or Cmd on Mac) to open. Saves accidentally
  launching a browser while selecting near a URL; matches the
  VS Code terminal convention.

---

## [0.3.1] - vim-in-terminal works, multi-select robust across WebViews

### Bug fixes

- **vim / less / bash readline froze on Ctrl+F** - the in-app
  scrollback search bar was bound to Ctrl+F, intercepting it from
  the remote shell. Vim's page-forward, less's forward-screen,
  and bash readline's forward-char all silently went to the
  search input which then stole focus. Moved the shortcut to
  **Ctrl+Shift+F** (Cmd+Shift+F on Mac). Plain Ctrl+F now reaches
  the shell as it should.
- **Multi-select (Ctrl/Cmd+click + Shift+click) didn't work for
  some users** - some WebView2 / WebKitGTK builds drop modifier
  flags off the `click` event when the target is `draggable=true`.
  Added a mousedown-time modifier capture as a fallback across
  TreeNode, Sidebar root-conn rows, CredentialList, and
  CredFolderNode. Sidebar root-conn rows additionally gained the
  missing Ctrl/Shift handlers (only TreeNode had them before - a
  root-level connection couldn't multi-select at all).

---

## [0.3.0] - TLS SNI decoder, DHCP xid transaction grouping, verbose multi-line fix

### tcpdump

- **TLS ClientHello SNI decoder** - verbose mode now uses
  `tcpdump -v -X`. The hex+ASCII dump is re-assembled into raw
  bytes and walked through the TLS record → handshake →
  extensions to pull the SNI hostname. Decode tab shows
  "TLS ClientHello SNI: example.com" for any tcp/443 or
  tcp/8443 ClientHello. Truncated / non-ClientHello packets
  fail silently so the tab isn't littered.
- **DHCP transactions grouped by xid** - Decode tab now collapses
  packets sharing an xid into a single row with D / O / R / A
  pill stages (coloured per stage). Standard DORA cycles render
  as one timeline; non-DHCP decoded packets (DNS, ARP, TLS) drop
  into the flat list below.
- **BOOTP op inference** for non-standard captures. When the
  header is `BOOTP/DHCP, unknown (0x89)` (custom relay setups,
  port 67 → arbitrary), we infer BOOTREQUEST / BOOTREPLY from
  port direction (dst 67 = request, src 67 = reply) so the pill
  reads "BOOTREPLY" instead of "?".
- **Verbose multi-line parse fix** - tcpdump prints each packet
  on two lines under `-v`: timestamp + IP preamble, then
  "src.port > dst.port: …". The stdout pump now joins them
  before parsing so src/dst/proto are filled and packets
  actually reach the DHCP / TLS / DNS decoders.
- **Multi-line packet content** - full header + payload joined
  in `pkt.Raw` before `Decode()` runs, so regexes for fields
  like `xid` (which lives on the BOOTP header line, not the IP
  preamble) match correctly. Without this every packet collapsed
  into a single `(no xid)` transaction bucket.

---

## [0.2.1] - tcpdump payload decode (DHCP / DNS / ARP), modal selection fix

Follow-on to v0.2.0's Flows view - same feature family, no new
top-level surface.

### tcpdump

- **Decode tab** - new "Verbose (decode)" checkbox switches
  tcpdump from `-q` to `-v -nn`. Backend collects multi-line
  packet output and runs per-protocol parsers:
  - **DHCP** - DORA timeline summaries ("DHCPDISCOVER",
    "DHCPOFFER → 10.0.0.5", "DHCPACK → 10.0.0.5"); fields:
    msg_type / client_mac / requested_ip / assigned_ip /
    server_id / gateway / subnet_mask / lease_time / domain.
  - **DNS** - query qtype/qname + reply rrtype/rdata, txid,
    answer/auth/additional counts.
  - **ARP** - request/reply, target IP, sender, target MAC.
  Decoders + tests live in `internal/ssh/tcpdump_decode*.go`.

### UI / UX

- **Modal click-outside fixed** - selecting text and dragging out
  no longer tears down the modal. New `clickOutside` Svelte
  action tracks mousedown origin and only fires on
  press-AND-release outside. Applied across every modal
  (tcpdump, http, batch exec, snippet palette, quick palette,
  paste guard, prompt, credential create, …); HostKeyModal +
  VaultGate intentionally skipped (security choice).

---

## [0.2.0] - pane toolbar polish + tcpdump deep-dive scoped

### UI

- **Pane toolbar regrouped** - Copy / Tools / Session / Layout
  groups separated by subtle vertical dividers. Tools group:
  SFTP, tcpdump, HTTP. Session group: broadcast + reconnect.
  Broadcast button gets an orange-tinted icon + filled background
  when active so it stops disappearing among the others.

### Build

- Vite config silences the >500 KB chunk warning - desktop app
  loads from embedded FS so the warning is noise.

### Bug fixes

- Terminal scrollback was being re-fetched and re-written on every
  click in the terminal (parent `paneTabs.tabs` mutation made the
  `sessionId` prop look "fresh" to Svelte 5's $effect tracker).
  The visible buffer doubled with each click. Fixed by guarding
  the effect with an outer `wiredSid` ref and moving listener
  cleanup to `onDestroy` instead of the effect's return value.

### Docs / TODO

- New TODO entry: tcpdump packet flow + payload decode (Wireshark-
  lite). Conversation grouping, DHCP/ARP/DNS dissectors, optional
  tshark integration. Parked - design captured.

---

## [0.1.0] - first tagged release

The Wails v3 + Svelte 5 + Go rewrite reaches feature parity with
the daily-driver targets we set out to hit. Promoted from the
`wails3-experiment` branch to `main`.

### Connection management

- Folder tree with inherited settings (username, port, credential,
  jump chain, color tag, auto-reconnect, verbose, keepalive).
- Multi-select with tri-state batch editor (leave / inherit / set)
  per field including tags add/remove, color, credential, jump
  host, keepalive, auto-reconnect, verbose.
- Tag filter sidebar with plain tags AND auto-derived facets
  (`auth`, `user`, `via`, `port`).
- Drag & drop reorganisation (connections + folders) with
  before / after / inside drop intents.
- Quick palette (Ctrl+K) - fuzzy search across folders +
  connections.
- Custom icons (PNG / SVG / JPG / WebP / GIF, ≤ 256 KB),
  deduplicated by md5; "Choose existing" picker.
- Color tags with three resolution paths (connection override →
  folder ancestor → none); optional row-background tint.
- Right-click parity between connection and credential context
  menus (New subfolder / New X here / Rename / Move to / Delete /
  Export).
- Tree keyboard nav: Arrow Up/Down auto-select, Home/End,
  Arrow Left/Right collapse/expand, Enter to connect, Space to
  select.
- Sidebar scroll position survives every `tree.load()` reload.

### Credentials

- Vault: Argon2id (interactive-grade, m=19MiB t=2 p=1) +
  XChaCha20-Poly1305 AEAD; per-credential master record + file
  vault; optional OS keychain auto-unlock sidecar.
- Credential kinds: password, key (managed / file_ref / imported
  PEM), agent, opkssh, vault (placeholder).
- opkssh native (no external binary) - uses
  `openpubkey/openpubkey` + `openpubkey/opkssh` as Go libs.
- Credential folders, drag & drop reorganisation, icon parity
  with connections.
- Password strength meter on create / rotate / per-connection
  override.
- Idle auto-lock (`vault_autolock_minutes` setting, default off).

### Terminal

- xterm.js with WebGL renderer + canvas fallback; copy / paste
  modes (Windows / Linux / Mac), Ctrl+wheel zoom, Ctrl+F search,
  WebLinks addon.
- Multi-tab + binary pane splits (right / down / close); drag-out
  to detach to a second native window; drag-back to redock.
- Broadcast input across selected sessions, shared between
  windows (backend-owned membership).
- Themes (Catppuccin Mocha/Latte, One Dark Pro, Dracula, Nord,
  Solarized Dark/Light, Gruvbox Dark/Light, Tomorrow Night),
  configurable font family + size + scrollback limit.
- Paste guard for multi-line clipboard; per-session opt-out.
- Auto-close tab on clean exit (Ctrl+D), opt-in.
- Auto-reconnect with exponential backoff on unexpected
  disconnects.

### SFTP

- Per-session file browser with native OS drag-and-drop upload
  (files + directories) via Wails v3 `EnableFileDrop`.
- Pane-shared session model - open SFTP in a split without
  re-authenticating.

### Port forwards

- Local / remote / SOCKS5 dynamic forwards with byte counters,
  auto-start, OS-assigned port display.
- Isolated-browser launcher (Chromium / Firefox families) using
  a temporary profile so your main browser stays clean.
- Bookmark list per SOCKS5 forward - quick "open URL via this
  proxy".

### Power tools for sysadmins

- **Live tcpdump panel** - pane toolbar action; auth path
  auto-detects root / sudo-cached / sudo-prompt; auto-feeds the
  connection's saved password to sudo when applicable; live row
  stream with BPF + client-side filter; 5000-packet cap server-
  side.
- **HTTP / SOAP request modal** - GET / POST / PUT / PATCH /
  DELETE / HEAD / OPTIONS, headers + body, routes through the
  active session's SOCKS5 forward when present. JSON / XML
  pretty-print, TLS-skip-verify toggle.
- **Batch exec** - "Run command…" on a multi-selection. PTY-less
  parallel SSH (capped at 8 in flight) with per-host
  stdout / stderr / exit / duration aggregated in a modal.
  Save-as-snippet.
- **Snippets** (Ctrl+Shift+P) - fuzzy-search palette + CRUD in
  Settings; sends snippet body + newline to the active session.
- **Workspaces** - named tab bundles + CRUD. Status bar dropdown
  + Settings panel. Tabs carry optional group chips with
  deterministic colour from name.
- **Notes** - per-connection markdown with Edit / Preview
  toggle; HTTP/HTTPS links route to the system browser.
- **Live progress hint** on Connect (TCP dial → SSH handshake →
  Opening shell stages), friendly error messages with raw error
  behind a toggle.

### Import / export

- Devolutions RDM JSON import (folders, connections, jump
  chains, MD5-deduplicated icons).
- ssh_config import (ProxyJump chains; IdentityFile recorded in
  notes - we never auto-copy private keys off disk).
- Encrypted archive export / import (Argon2id + XChaCha20),
  TOML / JSON. Credentials excluded by default. Full OLD → NEW
  ID remap for cross-machine restore.
- Per-connection / multi-select right-click → Export modal.

### Observability

- In-app log tail (Settings → Logs) backed by a 2000-line ring
  buffer.
- Rolling log file at `%APPDATA%\ssh-tool\logs\app.log`
  (equivalent XDG path on Linux), 5 MiB cap, 3 historical files.

### UI / UX

- Density preference (compact / comfortable / cozy) + base font
  size in Settings → Appearance.
- Status bar (22 px) at the bottom: live session count, broadcast
  indicator, focused-pane info, vault state, Workspaces dropdown.
- Configurable connect timeout (Settings → Connection).
- Searchable credential dropdowns in DetailPane + JumpChainEditor
  (scales to 200+ credentials).
- Quick-action row: Copy Host / User / Password / ssh-command,
  Launch in system terminal (Windows Terminal / Terminal.app /
  Linux emulators).

### Multi-window (Wails v3)

- Native multi-window: drag a tab out of the tabbar to detach into
  a fresh top-level window; drag back to redock. Sessions live in
  the shared backend pool; scrollback survives the move.
- Detached windows auto-close once their last tab is gone (e.g.
  Ctrl+D); main window's session counter stays accurate.

### Schema

- Migrations 1..10. Auto-migrates older stores.

---

## Pre-history

For the long path leading here - Rust + Tauri prototype, the
russh / opkssh incompatibility that forced the move to Go,
Wails v2 phase, the v3 alpha experiment - see `CLAUDE.md` and the
commit history. The `rust-legacy` branch preserves the Rust
implementation; do not merge it back.
