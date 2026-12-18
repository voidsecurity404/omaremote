import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import Quickshell
import Quickshell.Io
import qs.Commons
import qs.Commons as Commons
import qs.Ui
import "Model.js" as Model

// Omaremote bar widget: an icon that shows whether the Telegram remote is
// off, online or in use, and a panel to set it up (bot token, admin ID), turn
// it on or off, manage the PIN and see live activity.
//
// Everything goes through the `omaremote` CLI. The token and PIN are written
// to the CLI's stdin, never put on a command line, and every text that comes
// back from the daemon is shown as plain text.
Panel {
  id: root
  moduleName: "sar1k.omaremote"
  ipcTarget: "sar1k.omaremote"

  implicitWidth: button.implicitWidth
  implicitHeight: button.implicitHeight

  Commons.Translations { id: strings; directory: Qt.resolvedUrl("i18n") }

  // `make install` puts the CLI in ~/.local/bin, the Arch package in /usr/bin.
  // OMAREMOTE_CLI (an absolute path) is for development and tests.
  readonly property var cliCandidates: {
    var list = [Quickshell.env("HOME") + "/.local/bin/omaremote", "/usr/bin/omaremote"]
    var dev = String(Quickshell.env("OMAREMOTE_CLI") || "")
    return dev.charAt(0) === "/" ? [dev] : list
  }
  property int cliIndex: 0
  property int startFailures: 0
  readonly property string cli: cliCandidates[cliIndex]

  // Latest status from `omaremote watch` (null until the daemon answers).
  property var remote: null
  property bool daemonUp: false
  property bool cliMissing: false
  // Where to get the Omaremote service when it is not installed.
  readonly property string installGuideUrl: "https://github.com/voidsecurity404/omaremote#install"
  // The script beside this file that installs or updates the service (see
  // its header for every step it takes).
  readonly property string installerPath: decodeURIComponent(String(Qt.resolvedUrl("install-service.sh")).replace(/^file:\/\//, ""))
  readonly property bool serviceOutdated: !!(remote && Model.serviceOutdated(remote.version))
  property bool gotLine: false

  // Result of the last action, shown under the hero.
  property string notice: ""
  property bool noticeError: false
  property string busyAction: ""
  property bool panicArmed: false
  // A removal waiting for its second click: "pin-clear", "biometric-reset" or "".
  property string removeArmed: ""
  property real nowMs: Date.now()

  readonly property string phase: Model.phase(remote, daemonUp, cliMissing)
  readonly property bool configured: !!(remote && remote.configured)
  readonly property var warningList: Model.warnings(remote)
  readonly property string webUrl: Model.webappUrl(remote)

  readonly property color foreground: bar ? bar.foreground : Commons.Color.foreground
  readonly property color urgentColor: bar ? bar.urgent : Commons.Color.urgent
  readonly property color dim: Qt.darker(foreground, 1.55)
  readonly property string fontFamily: bar ? bar.fontFamily : Style.font.family

  function phaseText(p) {
    if (p === "online" || p === "active") {
      var handle = Model.botHandle(remote)
      return handle !== "" ? strings.t("phase." + p + "Bot").arg(handle) : strings.t("phase." + p)
    }
    return strings.t("phase." + p)
  }

  function activityText() {
    if (!remote) return ""
    var parts = []
    if (remote.sessions > 0) parts.push(strings.tn("activity.sessions", remote.sessions).arg(Commons.I18n.formatNumber(remote.sessions)))
    if (remote.terminals > 0) parts.push(strings.tn("activity.terminals", remote.terminals).arg(Commons.I18n.formatNumber(remote.terminals)))
    if (remote.live_screens > 0) parts.push(strings.tn("activity.live", remote.live_screens).arg(Commons.I18n.formatNumber(remote.live_screens)))
    if (remote.jobs > 0) parts.push(strings.tn("activity.jobs", remote.jobs).arg(Commons.I18n.formatNumber(remote.jobs)))
    return parts.length > 0 ? parts.join(" · ") : strings.t("activity.none")
  }

  function lastActivityText() {
    var e = remote ? remote.last_activity : null
    if (!e) return ""
    var mins = Model.minutesAgo(e.time, nowMs)
    var when = mins < 1 ? strings.t("time.now") : strings.tn("time.minutesAgo", mins).arg(Commons.I18n.formatNumber(mins))
    var source = strings.t("source." + Model.clean(e.source, 16))
    return strings.t("activity.last").arg(Model.clean(e.action, 60)).arg(source).arg(when)
  }

  // ---- watching the daemon -------------------------------------------------

  function onWatchLine(line) {
    var msg = Model.parseLine(line)
    if (!msg) return
    gotLine = true
    cliMissing = false
    startFailures = 0
    if (msg.kind === "offline") {
      daemonUp = false
      return
    }
    remote = msg.data
    daemonUp = true
  }

  Process {
    id: watcher
    command: [root.cli, "watch"]
    running: true
    stdout: SplitParser { onRead: function(line) { root.onWatchLine(line) } }
    onRunningChanged: {
      if (running) return
      root.daemonUp = false
      // A watcher that never printed a line could not even start: try the
      // other install location, and call it missing once both failed.
      if (!root.gotLine) {
        root.startFailures++
        root.cliIndex = (root.cliIndex + 1) % root.cliCandidates.length
        root.cliMissing = root.startFailures >= root.cliCandidates.length
      }
      root.gotLine = false
      restartTimer.restart()
    }
  }

  Timer {
    id: restartTimer
    interval: root.cliMissing ? 15000 : (root.startFailures > 0 ? 300 : 4000)
    onTriggered: watcher.running = true
  }

  // Keeps "5 minutes ago" fresh, only while the panel is open.
  Timer {
    interval: 30000
    repeat: true
    running: root.opened
    onTriggered: root.nowMs = Date.now()
  }

  // ---- running CLI actions ---------------------------------------------------

  property var queue: []

  // The bot and Mini App language: "ru" or "en" ("" until the daemon says).
  function languageSetting() {
    var l = root.remote ? Model.clean(root.remote.language, 8) : ""
    return ["ru", "en"].indexOf(l) >= 0 ? l : ""
  }

  function run(action, args, input) {
    var q = queue.slice()
    q.push({ action: action, args: args, input: input || "" })
    queue = q
    pump()
  }

  function pump() {
    if (actionProc.running || queue.length === 0) return
    var q = queue.slice()
    var job = q.shift()
    queue = q
    busyAction = job.action
    actionProc.job = job
    actionProc.outText = ""
    actionProc.exited = false
    actionProc.streamDone = false
    actionProc.command = [root.cli].concat(job.args).concat(["--json"])
    actionProc.running = true
    actionWatchdog.restart()
  }

  function finish(job, text) {
    actionWatchdog.stop()
    var r = Model.parseResult(text)
    busyAction = ""
    if (r.ok) {
      noticeError = false
      if (job.action === "test") notice = strings.t("notice.testSent").arg(r.data && r.data.username ? "@" + Model.clean(r.data.username, 64) : "")
      else notice = strings.t("notice." + job.action)
      if (r.data && r.data.version) { remote = r.data; daemonUp = true }
    } else {
      noticeError = true
      notice = r.error !== "" ? r.error : strings.t("notice.failed")
    }
    noticeTimer.restart()
  }

  Process {
    id: actionProc
    property var job: null
    property string outText: ""
    property bool exited: false
    property bool streamDone: false
    stdinEnabled: true
    onStarted: {
      // Secrets travel over stdin so they never show up in `ps`.
      if (job && job.input !== "") write(job.input + "\n")
    }
    stdout: StdioCollector {
      waitForEnd: true
      onStreamFinished: {
        actionProc.outText = String(text || "")
        actionProc.streamDone = true
        actionProc.complete()
      }
    }
    onExited: function(exitCode) {
      exited = true
      complete()
    }
    function complete() {
      if (!exited || !streamDone || !job) return
      var j = job
      job = null
      root.finish(j, outText)
      Qt.callLater(root.pump)
    }
    onRunningChanged: {
      // A binary that cannot start never exits or streams: unblock the queue.
      if (!running && job && !exited) {
        Qt.callLater(function() {
          if (actionProc.job && !actionProc.exited) {
            var j = actionProc.job
            actionProc.job = null
            root.finish(j, "")
            root.pump()
          }
        })
      }
    }
  }

  // Every CLI call ends within 30 s (its own timeouts). One that does not
  // (a hung daemon) must not block the queue and leave every button disabled.
  Timer {
    id: actionWatchdog
    interval: 90000
    onTriggered: {
      if (!actionProc.job) return
      var j = actionProc.job
      actionProc.job = null
      actionProc.running = false
      root.finish(j, "")
      root.noticeError = true
      root.notice = strings.t("notice.timeout")
      Qt.callLater(root.pump)
    }
  }

  Timer {
    id: removeTimer
    interval: 4000
    onTriggered: root.removeArmed = ""
  }

  // Removing the PIN or Face ID takes two clicks, like the panic button.
  function armedRemove(action, args) {
    if (removeArmed !== action) {
      removeArmed = action
      removeTimer.restart()
      return
    }
    removeArmed = ""
    removeTimer.stop()
    run(action, args)
  }

  Timer {
    id: noticeTimer
    interval: root.noticeError ? 12000 : 5000
    onTriggered: root.notice = ""
  }

  Timer {
    id: panicTimer
    interval: 4000
    onTriggered: root.panicArmed = false
  }

  function toggleRemote() {
    if (!configured || !daemonUp) {
      open()
      return
    }
    run(remote.enabled ? "disable" : "enable", [remote.enabled ? "disable" : "enable"])
  }

  function copyUrl() {
    if (webUrl === "") return
    Util.execArgv(["wl-copy", "--", webUrl])
    noticeError = false
    notice = strings.t("notice.copied")
    noticeTimer.restart()
  }

  function installCloudflared() {
    Util.execArgv(["omarchy-launch-floating-terminal-with-presentation",
                   "omarchy pkg add cloudflared && " + Util.shellQuote(root.cli) + " restart-tunnel"])
  }

  // Runs install-service.sh in a visible terminal: it downloads the pinned
  // release, checks its SHA-256 sum and installs or updates the service.
  function installService() {
    Util.execArgv(["omarchy-launch-floating-terminal-with-presentation",
                   "bash " + Util.shellQuote(root.installerPath)])
  }

  function startDaemon() {
    Util.execArgv(["systemctl", "--user", "enable", "--now", "omaremote.service"])
    noticeError = false
    notice = strings.t("notice.starting")
    noticeTimer.restart()
  }

  onOpenedChanged: if (opened) {
    nowMs = Date.now()
    panicArmed = false
    removeArmed = ""
  }

  ShellIpc {
    target: "sar1k.omaremote.remote"
    function toggle(): string { root.toggleRemote(); return "ok" }
    function status(): string { return root.phase }
  }

  // ---- bar icon --------------------------------------------------------------

  BarIconButton {
    id: button
    anchors.fill: parent
    bar: root.bar
    text: Model.glyph(root.phase)
    active: Model.urgent(root.phase)
    opacity: Model.dimmed(root.phase) ? 0.55 : 1.0
    tooltipText: "Omaremote — " + root.phaseText(root.phase)
    onPressed: function(mouseButton) {
      if (mouseButton === Qt.RightButton) root.toggleRemote()
      else root.toggle()
    }
  }

  // ---- panel -------------------------------------------------------------------

  KeyboardPanel {
    id: panel
    anchorItem: button
    owner: root
    bar: root.bar
    open: root.opened
    focusTarget: panel.loadedContent
    contentWidth: panel.fittedContentWidth(Style.space(400))
    // Grows with its content up to the screen height; beyond that it scrolls.
    contentHeight: panel.fittedContentHeight(panel.loadedContentHeight)

    content: PanelKeyCatcher {
      id: keyCatcher
      readonly property bool editing: tokenField.activeFocus || adminField.activeFocus || pinField.activeFocus
      implicitHeight: column.implicitHeight
      anchors.fill: parent
      blocked: editing
      onCloseRequested: root.close()
      onTabRequested: function(direction) { root.switchPanel(direction) }

      component PlainLabel: Text {
        textFormat: Text.PlainText
        color: root.foreground
        font.family: root.fontFamily
        font.pixelSize: Style.font.body
        wrapMode: Text.WordWrap
      }

      component PlainHint: Text {
        textFormat: Text.PlainText
        color: root.dim
        font.family: root.fontFamily
        font.pixelSize: Style.font.bodySmall
        wrapMode: Text.WordWrap
      }

      Flickable {
        id: flick
        anchors.fill: parent
        contentWidth: width
        contentHeight: column.implicitHeight
        clip: true
        boundsBehavior: Flickable.StopAtBounds
        flickableDirection: Flickable.VerticalFlick
        interactive: contentHeight > height
        ScrollBar.vertical: ScrollBar { policy: ScrollBar.AsNeeded }

        Column {
          id: column
          width: flick.width
          spacing: Style.space(12)

          PanelHero {
            id: hero
            width: parent.width
            title: "Omaremote"
            meta: root.phaseText(root.phase)
            detail: root.phase === "active" || root.phase === "online" ? root.activityText() : ""
            foreground: root.foreground
            fontFamily: root.fontFamily
            iconOpacity: Model.dimmed(root.phase) ? 0.5 : 1.0
            iconComponent: Component {
              Text {
                textFormat: Text.PlainText
                text: Model.glyph(root.phase)
                color: Model.urgent(root.phase) ? root.urgentColor : root.foreground
                font.family: root.fontFamily
                font.pixelSize: Style.font.display
              }
            }
            trailingControl: Component {
              ToggleSwitch {
                id: powerSwitch
                visible: root.daemonUp
                checked: !!(root.remote && root.remote.enabled)
                busy: root.busyAction === "enable" || root.busyAction === "disable" || root.phase === "starting"
                interactive: root.configured
                foreground: root.foreground
                onToggled: root.toggleRemote()

                PanelToolTip {
                  visible: powerSwitch.containsMouse
                  text: root.configured ? strings.t("hero.toggleHint") : strings.t("hero.setupFirst")
                  fontFamily: root.fontFamily
                }
              }
            }
          }

          PlainLabel {
            visible: root.notice !== ""
            width: parent.width
            text: root.notice
            color: root.noticeError ? root.urgentColor : root.foreground
            font.pixelSize: Style.font.bodySmall
          }

          // ---- daemon missing / stopped ----
          Column {
            visible: root.phase === "missing" || root.phase === "down"
            width: parent.width
            spacing: Style.space(8)

            PlainHint {
              width: parent.width
              text: root.phase === "missing" ? strings.t("down.missing") : strings.t("down.stopped")
            }
            Button {
              visible: root.phase === "down"
              text: strings.t("down.start")
              foreground: root.foreground
              fontFamily: root.fontFamily
              onClicked: root.startDaemon()
            }
            Button {
              visible: root.phase === "missing"
              text: strings.t("down.install")
              foreground: root.foreground
              fontFamily: root.fontFamily
              onClicked: root.installService()
            }
            Button {
              visible: root.phase === "missing"
              text: strings.t("down.guide")
              foreground: root.foreground
              fontFamily: root.fontFamily
              onClicked: Qt.openUrlExternally(root.installGuideUrl)
            }
          }

          // ---- the service is older than the one this widget installs ----
          Column {
            visible: root.daemonUp && root.serviceOutdated
            width: parent.width
            spacing: Style.space(6)

            PlainLabel {
              width: parent.width
              text: strings.t("update.available").arg(Model.SERVICE_VERSION).arg(root.remote ? Model.clean(root.remote.version, 40) : "")
              font.pixelSize: Style.font.bodySmall
            }
            Button {
              text: strings.t("update.install")
              foreground: root.foreground
              fontFamily: root.fontFamily
              onClicked: root.installService()
            }
          }

          // ---- warnings ----
          Repeater {
            model: root.daemonUp ? root.warningList : []
            delegate: Column {
              required property string modelData
              width: column.width
              spacing: Style.space(6)

              PlainLabel {
                width: parent.width
                text: "⚠ " + strings.t("warning." + modelData)
                color: modelData === "no_second_factor" ? root.foreground : root.urgentColor
                font.pixelSize: Style.font.bodySmall
              }
              Button {
                visible: modelData === "cloudflared_missing"
                text: strings.t("warning.installCloudflared")
                foreground: root.foreground
                fontFamily: root.fontFamily
                onClicked: root.installCloudflared()
              }
            }
          }

          PlainLabel {
            visible: root.daemonUp && !!(root.remote && root.remote.bot_error) && root.phase === "error"
            width: parent.width
            text: root.remote ? Model.clean(root.remote.bot_error, 300) : ""
            color: root.urgentColor
            font.pixelSize: Style.font.bodySmall
          }

          // ---- Telegram ----
          PanelSeparator { foreground: root.foreground; visible: root.daemonUp }
          PanelSectionHeader {
            visible: root.daemonUp
            text: strings.t("section.telegram")
            foreground: root.foreground
            fontFamily: root.fontFamily
          }

          Column {
            visible: root.daemonUp
            width: parent.width
            spacing: Style.space(8)

            RowLayout {
              width: parent.width
              spacing: Style.space(8)
              PlainLabel { text: strings.t("telegram.token"); Layout.fillWidth: true; wrapMode: Text.NoWrap }
              PlainHint {
                text: root.remote && root.remote.token_masked ? Model.clean(root.remote.token_masked, 40) : strings.t("telegram.notSet")
                wrapMode: Text.NoWrap
              }
            }
            RowLayout {
              width: parent.width
              spacing: Style.space(8)
              TextField {
                id: tokenField
                Layout.fillWidth: true
                password: true
                foreground: root.foreground
                placeholderText: strings.t("telegram.tokenPlaceholder")
                maximumLength: 100
                inputMethodHints: Qt.ImhNoPredictiveText | Qt.ImhSensitiveData | Qt.ImhNoAutoUppercase
                onAccepted: saveToken.clicked()
              }
              Button {
                id: saveToken
                text: root.busyAction === "set-token" ? strings.t("busy") : strings.t("save")
                enabled: Model.validToken(tokenField.text) && root.busyAction === ""
                foreground: root.foreground
                fontFamily: root.fontFamily
                onClicked: {
                  if (!Model.validToken(tokenField.text)) return
                  root.run("set-token", ["set-token"], tokenField.text.trim())
                  tokenField.text = ""
                }
              }
            }
            PlainHint {
              visible: tokenField.text !== "" && !Model.validToken(tokenField.text)
              width: parent.width
              text: strings.t("telegram.tokenInvalid")
              color: root.urgentColor
            }

            RowLayout {
              width: parent.width
              spacing: Style.space(8)
              PlainLabel { text: strings.t("telegram.admin"); Layout.fillWidth: true; wrapMode: Text.NoWrap }
              PlainHint {
                text: root.remote && root.remote.admin_id ? String(root.remote.admin_id) : strings.t("telegram.notSet")
                wrapMode: Text.NoWrap
              }
            }
            RowLayout {
              width: parent.width
              spacing: Style.space(8)
              TextField {
                id: adminField
                Layout.fillWidth: true
                foreground: root.foreground
                placeholderText: strings.t("telegram.adminPlaceholder")
                maximumLength: 16
                inputMethodHints: Qt.ImhDigitsOnly
                validator: RegularExpressionValidator { regularExpression: /[0-9]{0,16}/ }
                onAccepted: saveAdmin.clicked()
              }
              Button {
                id: saveAdmin
                text: strings.t("save")
                enabled: Model.validAdmin(adminField.text) && root.busyAction === ""
                foreground: root.foreground
                fontFamily: root.fontFamily
                onClicked: {
                  if (!Model.validAdmin(adminField.text)) return
                  root.run("set-admin", ["set-admin", adminField.text.trim()])
                  adminField.text = ""
                }
              }
            }

            PlainHint {
              width: parent.width
              text: strings.t("telegram.help")
            }

            RowLayout {
              visible: root.configured
              width: parent.width
              spacing: Style.space(8)
              Button {
                text: root.busyAction === "test" ? strings.t("busy") : strings.t("telegram.test")
                enabled: root.configured && root.busyAction === ""
                foreground: root.foreground
                fontFamily: root.fontFamily
                onClicked: root.run("test", ["test"])
              }
              Item { Layout.fillWidth: true }
            }
          }

          // ---- WebApp ----
          PanelSeparator { foreground: root.foreground; visible: root.daemonUp && root.configured }
          PanelSectionHeader {
            visible: root.daemonUp && root.configured
            text: strings.t("section.webapp")
            foreground: root.foreground
            fontFamily: root.fontFamily
          }
          Column {
            visible: root.daemonUp && root.configured
            width: parent.width
            spacing: Style.space(8)

            PlainHint {
              width: parent.width
              text: root.remote ? strings.t("tunnel." + Model.clean(root.remote.tunnel_state, 16)) + (Model.webappHost(root.remote) !== "" ? " · " + Model.webappHost(root.remote) : "") : ""
            }
            PlainHint {
              visible: !!(root.remote && root.remote.tunnel_error)
              width: parent.width
              text: root.remote ? Model.clean(root.remote.tunnel_error, 200) : ""
              color: root.urgentColor
            }
            RowLayout {
              width: parent.width
              spacing: Style.space(8)
              Button {
                visible: root.webUrl !== ""
                text: strings.t("webapp.copy")
                foreground: root.foreground
                fontFamily: root.fontFamily
                onClicked: root.copyUrl()
              }
              Button {
                visible: !!(root.remote && root.remote.enabled && root.remote.tunnel_provider === "cloudflared")
                text: strings.t("webapp.newLink")
                enabled: root.busyAction === ""
                foreground: root.foreground
                fontFamily: root.fontFamily
                onClicked: root.run("restart-tunnel", ["restart-tunnel"])
              }
              Item { Layout.fillWidth: true }
            }
          }

          // ---- Security ----
          PanelSeparator { foreground: root.foreground; visible: root.daemonUp }
          PanelSectionHeader {
            visible: root.daemonUp
            text: strings.t("section.security")
            foreground: root.foreground
            fontFamily: root.fontFamily
          }
          Column {
            visible: root.daemonUp
            width: parent.width
            spacing: Style.space(8)

            RowLayout {
              width: parent.width
              spacing: Style.space(8)
              PlainLabel { text: "PIN"; Layout.fillWidth: true; wrapMode: Text.NoWrap }
              PlainHint { text: root.remote && root.remote.pin_set ? strings.t("on") : strings.t("off"); wrapMode: Text.NoWrap }
            }
            RowLayout {
              width: parent.width
              spacing: Style.space(8)
              TextField {
                id: pinField
                Layout.fillWidth: true
                password: true
                foreground: root.foreground
                placeholderText: root.remote && root.remote.pin_set ? strings.t("security.pinChange") : strings.t("security.pinNew")
                maximumLength: 12
                inputMethodHints: Qt.ImhDigitsOnly | Qt.ImhSensitiveData
                validator: RegularExpressionValidator { regularExpression: /[0-9]{0,12}/ }
                onAccepted: savePin.clicked()
              }
              Button {
                id: savePin
                text: strings.t("save")
                enabled: Model.validPin(pinField.text) && root.busyAction === ""
                foreground: root.foreground
                fontFamily: root.fontFamily
                onClicked: {
                  if (!Model.validPin(pinField.text)) return
                  root.run("pin-set", ["pin", "set"], pinField.text)
                  pinField.text = ""
                }
              }
              Button {
                visible: !!(root.remote && root.remote.pin_set)
                text: root.removeArmed === "pin-clear" ? strings.t("removeConfirm") : strings.t("remove")
                active: root.removeArmed === "pin-clear"
                enabled: root.busyAction === ""
                foreground: root.removeArmed === "pin-clear" ? root.urgentColor : root.foreground
                fontFamily: root.fontFamily
                onClicked: root.armedRemove("pin-clear", ["pin", "clear"])
              }
            }
            PlainHint {
              width: parent.width
              text: root.removeArmed !== "" && !(root.remote && root.remote.pin_set && root.remote.biometric_set)
                ? strings.t("security.pinRemoveHint")
                : strings.t("security.pinHelp")
              color: root.removeArmed !== "" ? root.urgentColor : root.dim
            }

            RowLayout {
              width: parent.width
              spacing: Style.space(8)
              PlainLabel { text: strings.t("security.biometric"); Layout.fillWidth: true; wrapMode: Text.NoWrap }
              PlainHint { text: root.remote && root.remote.biometric_set ? strings.t("on") : strings.t("off"); wrapMode: Text.NoWrap }
              Button {
                visible: !!(root.remote && root.remote.biometric_set)
                text: root.removeArmed === "biometric-reset" ? strings.t("removeConfirm") : strings.t("remove")
                active: root.removeArmed === "biometric-reset"
                enabled: root.busyAction === ""
                foreground: root.removeArmed === "biometric-reset" ? root.urgentColor : root.foreground
                fontFamily: root.fontFamily
                onClicked: root.armedRemove("biometric-reset", ["biometric", "reset"])
              }
            }

            RowLayout {
              // Only worth a line when something is open to sign out.
              visible: !!(root.remote && (root.remote.sessions > 0 || root.remote.terminals > 0))
              width: parent.width
              spacing: Style.space(8)
              PlainLabel {
                Layout.fillWidth: true
                text: root.remote ? strings.tn("security.sessions", root.remote.sessions || 0).arg(Commons.I18n.formatNumber(root.remote.sessions || 0)) : ""
              }
              Button {
                text: strings.t("security.revoke")
                enabled: root.busyAction === ""
                foreground: root.foreground
                fontFamily: root.fontFamily
                onClicked: root.run("revoke", ["revoke"])
              }
            }
          }

          // ---- Activity ----
          PanelSeparator { foreground: root.foreground; visible: root.daemonUp && root.configured }
          PanelSectionHeader {
            visible: root.daemonUp && root.configured
            text: strings.t("section.activity")
            foreground: root.foreground
            fontFamily: root.fontFamily
          }
          Column {
            visible: root.daemonUp && root.configured
            width: parent.width
            spacing: Style.space(6)

            PlainLabel { width: parent.width; text: root.activityText() }
            PlainHint { visible: text !== ""; width: parent.width; text: root.lastActivityText() }
            RowLayout {
              visible: !!(root.remote && root.remote.pending_power)
              width: parent.width
              spacing: Style.space(8)
              PlainLabel {
                Layout.fillWidth: true
                color: root.urgentColor
                text: root.remote && root.remote.pending_power
                  ? strings.t("activity.pending").arg(strings.t("power." + Model.clean(root.remote.pending_power.action, 16))).arg(Model.clock(root.remote.pending_power.at))
                  : ""
              }
              Button {
                text: strings.t("cancel")
                foreground: root.foreground
                fontFamily: root.fontFamily
                onClicked: root.run("cancel", ["cancel"])
              }
            }
          }

          // ---- footer ----
          PanelSeparator { foreground: root.foreground; visible: root.daemonUp }
          // The language the bot and the Mini App speak (this panel follows
          // Omarchy's own language).
          Column {
            visible: root.daemonUp
            width: parent.width
            spacing: Style.space(6)

            PlainLabel { width: parent.width; text: strings.t("footer.language") }
            ButtonGroup {
              id: languageGroup
              options: [
                { value: "ru", label: "Русский" },
                { value: "en", label: "English" }
              ]
              value: root.languageSetting()
              foreground: root.foreground
              fontFamily: root.fontFamily
              focusable: false
              enabled: root.busyAction !== "language"
              onChanged: function(v) {
                if (v !== root.languageSetting()) root.run("language", ["set", "language", v])
              }
            }
          }
          RowLayout {
            visible: root.daemonUp
            width: parent.width
            spacing: Style.space(8)

            PlainLabel { text: strings.t("footer.autostart"); Layout.fillWidth: true }
            ToggleSwitch {
              checked: !!(root.remote && root.remote.autostart)
              busy: root.busyAction === "autostart"
              foreground: root.foreground
              onToggled: root.run("autostart", ["set", "autostart", checked ? "false" : "true"])
            }
          }
          RowLayout {
            visible: root.daemonUp && root.configured
            width: parent.width
            spacing: Style.space(8)

            PlainHint { Layout.fillWidth: true; text: root.panicArmed ? strings.t("footer.panicConfirm") : strings.t("footer.panicHelp") }
            Button {
              text: root.panicArmed ? strings.t("footer.panicNow") : strings.t("footer.panic")
              active: root.panicArmed
              foreground: root.panicArmed ? root.urgentColor : root.foreground
              fontFamily: root.fontFamily
              onClicked: {
                if (!root.panicArmed) {
                  root.panicArmed = true
                  panicTimer.restart()
                  return
                }
                root.panicArmed = false
                root.run("panic", ["panic"])
              }
            }
          }
        }
      }
    }
  }
}
