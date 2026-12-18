import QtQuick
import Quickshell
import qs.Commons

// Loads the real Omaremote bar widget inside a Quickshell instance and drives
// its action pipeline against an isolated daemon (see run.sh). Every line
// starting with "HARNESS" is read by run.sh.
ShellRoot {
  id: root
  property var w: null
  property int index: -1
  property int passed: 0
  property int failed: 0
  property real deadline: 0
  readonly property string widgetUrl: "@WIDGET_URL@"
  readonly property string cli: Quickshell.env("OMAREMOTE_CLI")

  function log(m) { console.log("HARNESS " + m) }
  function st() { return w && w.remote ? w.remote : ({}) }

  // Each step: name, act() run once, until() polled, timeout in ms.
  readonly property var steps: [
    { name: "widget shows the setup state", act: function() {},
      until: function() { return w.phase === "setup" && w.warningList.indexOf("not_configured") !== -1 && w.warningList.indexOf("no_second_factor") !== -1 } },
    { name: "installer script sits beside the widget; no update offered for this service", act: function() {},
      until: function() { return /^\/.*\/install-service\.sh$/.test(w.installerPath) && w.serviceOutdated === false } },
    { name: "Install Omaremote opens a terminal (stubbed by run.sh)", act: function() { w.installService() },
      until: function() { return true } },
    { name: "set admin ID", act: function() { w.run("set-admin", ["set-admin", "4242"]) },
      until: function() { return st().admin_id === 4242 && w.busyAction === "" && !w.noticeError && w.notice !== "" } },
    { name: "set PIN over stdin clears the no-PIN warning", act: function() { w.run("pin-set", ["pin", "set"], "258013") },
      until: function() { return st().pin_set === true && w.warningList.indexOf("no_second_factor") === -1 && !w.noticeError } },
    { name: "one click on Remove only arms it; the PIN stays", act: function() { w.armedRemove("pin-clear", ["pin", "clear"]) },
      until: function() { return w.removeArmed === "pin-clear" && w.queue.length === 0 && w.busyAction === "" && st().pin_set === true } },
    { name: "the second click removes the PIN", act: function() { w.armedRemove("pin-clear", ["pin", "clear"]) },
      until: function() { return w.removeArmed === "" && st().pin_set === false && !w.noticeError } },
    { name: "a bad token is rejected with an error notice", act: function() { w.run("set-token", ["set-token"], "not-a-token") },
      until: function() { return w.busyAction === "" && w.noticeError && w.notice.indexOf("token") !== -1 && !w.configured } },
    { name: "autostart off", act: function() { w.run("autostart", ["set", "autostart", "false"]) },
      until: function() { return st().autostart === false && !w.noticeError } },
    { name: "queued actions run in order", act: function() {
        w.run("pin-set", ["pin", "set"], "111122")
        w.run("autostart", ["set", "autostart", "true"])
        w.run("pin-clear", ["pin", "clear"])
      },
      until: function() { return w.queue.length === 0 && w.busyAction === "" && st().pin_set === false && st().autostart === true && !w.noticeError && w.notice.length > 0 } },
    { name: "language: Russian", act: function() { w.run("language", ["set", "language", "ru"]) },
      until: function() { return st().language === "ru" && w.languageSetting() === "ru" && !w.noticeError } },
    { name: "language: English", act: function() { w.run("language", ["set", "language", "en"]) },
      until: function() { return st().language === "en" && w.languageSetting() === "en" && !w.noticeError } },
    { name: "language: Uzbek and auto are refused", act: function() { w.run("language", ["set", "language", "uz"]); w.run("language", ["set", "language", "auto"]) },
      until: function() { return w.queue.length === 0 && w.busyAction === "" && w.noticeError && st().language === "en" } },
    { name: "daemon stops: widget shows it is down", act: function() {
        Quickshell.execDetached(["kill", Quickshell.env("OMAREMOTE_TEST_DAEMON_PID")])
      },
      until: function() { return w.phase === "down" && !w.daemonUp }, timeout: 10000 },
    { name: "daemon returns: widget reconnects by itself", act: function() {
        Quickshell.execDetached(["sh", "-c", 'exec "$OMAREMOTE_CLI" daemon >>"$OMAREMOTE_HOME/daemon2.log" 2>&1'])
      },
      until: function() { return w.daemonUp && w.phase === "setup" && st().admin_id === 4242 }, timeout: 20000 },
  ]

  FloatingWindow { visible: false; implicitWidth: 10; implicitHeight: 10; Item { id: host; anchors.fill: parent } }

  function next() {
    index++
    if (index >= steps.length) {
      log("RESULT " + passed + "/" + steps.length)
      Qt.quit()
      return
    }
    var s = steps[index]
    deadline = Date.now() + (s.timeout || 8000)
    try { s.act() } catch (e) { log("FAIL " + s.name + ": " + e); failed++; next(); return }
  }

  Timer {
    interval: 100; repeat: true; running: true
    onTriggered: {
      if (!root.w) {
        var c = Qt.createComponent(root.widgetUrl)
        if (c.status !== Component.Ready) { root.log("FAIL load: " + c.errorString()); root.log("RESULT 0/" + root.steps.length); Qt.quit(); return }
        root.w = c.createObject(host, { moduleName: "harness" })
        root.next()
        return
      }
      var s = root.steps[root.index]
      var ok = false
      try { ok = s.until() } catch (e) { ok = false }
      if (ok) {
        root.log("PASS " + s.name)
        root.passed++
        root.next()
      } else if (Date.now() > root.deadline) {
        root.log("FAIL " + s.name + " (phase=" + root.w.phase + " notice='" + root.w.notice + "' busy='" + root.w.busyAction + "' status=" + JSON.stringify(root.st()).slice(0, 300) + ")")
        root.failed++
        root.next()
      }
    }
  }
}
