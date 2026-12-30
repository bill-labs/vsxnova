pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import VSXNova

Rectangle {
    id: page
    required property Machine backend
    required property bool fullscreen
    required property bool windowActive
    required property var media

    signal fullscreenRequested()
    signal midiRequested()
    signal mediaAction(string action, var device, url source)
    signal recordingRequested()
    signal powerOffRequested()

    readonly property int windowChromeHeight: toolbar.height + statusBar.height

    property bool mediaPickerOpen: false
    property bool mediaPending: false
    readonly property bool sessionActive: visible && backend.running
    readonly property bool canReveal: sessionActive && fullscreen && windowActive && !display.pointerOwned
    readonly property bool devicePopupOpen: statusBar.popupOpen || mediaPickerOpen
    readonly property bool popupOpen: toolbar.popupOpen || devicePopupOpen
    readonly property bool topShown: !fullscreen || backend.paused || toolbar.popupOpen || topEdge.revealed
    readonly property bool bottomShown: !fullscreen || backend.paused || devicePopupOpen || bottomEdge.revealed || !!message || mediaPending
    readonly property string fullscreenHint: qsTr("F11 · Windowed   Pause · Pause emulation")
    readonly property bool messageReadable: !!message && sessionActive && windowActive && !popupOpen && !statusBar.messageHovered
    property string message: ""
    property bool criticalMessage: false
    property int messageDuration: 0
    property string mouseHint: ""
    color: "black"
    clip: true

    function restoreFocus() {
        Qt.callLater(() => {
            if (page.sessionActive && page.windowActive && !page.popupOpen) {
                if (backend.paused)
                    toolbar.focusPause()
                else
                    display.forceActiveFocus()
            }
        })
    }

    function requestPowerOff() {
        statusBar.closePopups()
        toolbar.confirm(true)
    }

    function showMessage(text, critical = false) {
        if (!sessionActive || !text || (criticalMessage && !critical))
            return
        criticalMessage = critical
        messageDuration = Math.min(20000, Math.max(critical ? 7500 : 5000, 3000 + text.length * 65))
        message = text
        if (messageReadable)
            messageTimer.restart()
    }

    function clearMessage() {
        message = ""
        criticalMessage = false
    }

    function togglePause() {
        backend.setPaused(!backend.paused)
        restoreFocus()
    }

    onFullscreenChanged: {
        if (fullscreen)
            showMessage(display.pointerOwned ? display.mouseStatus : fullscreenHint)
        else if (message === fullscreenHint)
            clearMessage()
        restoreFocus()
    }

    onSessionActiveChanged: {
        if (!sessionActive) {
            toolbar.closePopups()
            statusBar.closePopups()
            messageTimer.stop()
            clearMessage()
            mouseHint = ""
        }
    }

    onWindowActiveChanged: {
        if (windowActive)
            restoreFocus()
        else if (sessionActive)
            display.capturePreview()
    }

    onMediaChanged: showMessage(media?.Error || "", true)
    onMessageReadableChanged: {
        if (messageReadable)
            messageTimer.restart()
        else
            messageTimer.stop()
    }

    Connections {
        target: page.backend
        function onNoticeRaised(message) { page.showMessage(message, true) }
    }

    QtObject {
        id: sessionHints
        property QtObject current: null
        readonly property bool allowed: page.sessionActive && page.windowActive && !page.popupOpen && !display.pointerOwned
    }

    Shortcut {
        sequence: "Pause"
        autoRepeat: false
        enabled: page.sessionActive && !page.popupOpen
        onActivated: page.togglePause()
    }

    Shortcut {
        sequence: "F11"
        autoRepeat: false
        enabled: page.sessionActive && !page.popupOpen
        onActivated: page.fullscreenRequested()
    }

    Shortcut {
        sequence: toolbar.resetShortcut
        autoRepeat: false
        enabled: page.sessionActive && !page.popupOpen
        onActivated: toolbar.confirm(false)
    }

    Shortcut {
        sequence: "Escape"
        autoRepeat: false
        enabled: page.sessionActive && page.backend.paused && !page.popupOpen
        onActivated: page.togglePause()
    }

    GuestDisplay {
        id: display
        objectName: "guestDisplay"
        anchors {
            top: page.fullscreen ? parent.top : toolbar.bottom
            bottom: page.fullscreen ? parent.bottom : statusBar.top
            left: parent.left
            right: parent.right
        }
        machine: page.backend
        onMouseStatusChanged: {
            if (pointerOwned) {
                page.mouseHint = mouseStatus
                page.showMessage(mouseStatus)
            } else if (page.message && page.message === page.mouseHint) {
                page.clearMessage()
            }
        }
    }

    Rectangle {
        objectName: "sessionPauseOverlay"
        anchors.fill: display
        visible: page.sessionActive && page.backend.paused
        color: "#4d000000"
        Accessible.role: Accessible.StaticText
        Accessible.name: qsTr("Paused")

        Rectangle {
            anchors.centerIn: parent
            width: pausedMessage.implicitWidth + 32
            height: pausedMessage.implicitHeight + 20
            radius: 12
            color: "#bf171b22"

            ColumnLayout {
                id: pausedMessage
                anchors.centerIn: parent
                spacing: 3
                ToolbarIcon {
                    Layout.alignment: Qt.AlignHCenter
                    implicitWidth: 56
                    implicitHeight: 56
                    symbol: ToolbarIcon.SessionPause
                    ink: "#f3f4f6"
                }
                Label {
                    Layout.alignment: Qt.AlignHCenter
                    color: "#f3f4f6"
                    text: qsTr("Pause / Esc · Resume")
                }
            }
        }
    }

    component RevealEdge: Item {
        id: edge
        required property bool panelHovered
        required property bool popupOpen
        property bool revealed: false
        width: parent.width
        height: 6
        z: 2
        visible: page.canReveal

        onVisibleChanged: {
            if (!visible)
                revealed = false
        }

        HoverHandler { id: pointer }
        Timer {
            interval: 200
            running: edge.visible && pointer.hovered && !edge.revealed
            onTriggered: edge.revealed = true
        }
        Timer {
            interval: 300
            running: edge.revealed && !pointer.hovered && !edge.panelHovered && !edge.popupOpen
            onTriggered: edge.revealed = false
        }
    }

    RevealEdge {
        id: topEdge
        anchors.top: parent.top
        panelHovered: toolbar.pointerOver
        popupOpen: toolbar.popupOpen
    }

    RevealEdge {
        id: bottomEdge
        anchors.bottom: parent.bottom
        panelHovered: statusBar.pointerOver
        popupOpen: page.devicePopupOpen
    }

    SessionToolbar {
        id: toolbar
        width: parent.width
        y: page.topShown ? 0 : -height
        z: 1
        visible: page.sessionActive && (page.topShown || y > -height)
        enabled: page.sessionActive && page.topShown
        paused: page.backend.paused
        fullscreen: page.fullscreen
        recording: page.backend.recording
        wavRecordingAvailable: page.backend.wavRecordingAvailable
        audioOutput: page.backend.audioOutput
        canSkipBoot: !!page.media.ResetToBASIC
        machineName: page.backend.title
        videoStats: display.videoStats
        hintGroup: sessionHints
        Behavior on y {
            enabled: page.fullscreen && page.sessionActive
            NumberAnimation { duration: 150; easing.type: Easing.OutCubic }
        }
        onPauseRequested: page.togglePause()
        onFullscreenRequested: page.fullscreenRequested()
        onRecordingRequested: page.recordingRequested()
        onPopupClosed: page.restoreFocus()
        onResetRequested: function(toBasic) {
            page.backend.reset(toBasic)
            page.restoreFocus()
        }
        onStopRequested: page.powerOffRequested()
    }

    SessionStatusBar {
        id: statusBar
        width: parent.width
        y: page.bottomShown ? parent.height - height : parent.height
        z: 1
        visible: page.sessionActive && (page.bottomShown || y < parent.height)
        enabled: page.sessionActive && page.bottomShown
        backend: page.backend
        devices: page.media.Devices || []
        mediaPending: page.mediaPending
        midiMix: page.backend.midiMix
        classroomLink: page.backend.classroomLink
        keyboardStatus: page.backend.keyboardStatus
        message: page.message || (page.mediaPending ? qsTr("Preparing media…") : "")
        criticalMessage: page.criticalMessage
        mouseStatus: display.mouseStatus
        mouseAvailable: page.backend.mouseAvailable
        mousePort: page.backend.mousePort
        pointerOwned: display.pointerOwned
        v9990Available: page.backend.v9990Available
        v9990Selected: page.backend.v9990Selected
        v9990SquarePixels: page.backend.v9990SquarePixels
        videoAutomatic: page.backend.videoAutomatic
        hintGroup: sessionHints
        Behavior on y {
            enabled: page.fullscreen && page.sessionActive
            NumberAnimation { duration: 150; easing.type: Easing.OutCubic }
        }
        onMediaAction: (action, device, source) => page.mediaAction(action, device, source)
        onMidiRequested: page.midiRequested()
        onVideoSourceRequested: v9990 => page.backend.selectVideoSource(v9990)
        onV9990SquarePixelsRequested: enabled => page.backend.setV9990SquarePixels(enabled, true)
        onVideoAutomaticRequested: automatic => page.backend.setVideoAutomatic(automatic)
        onMouseRequested: {
            if (page.backend.toggleMouse()) {
                const port = page.backend.mousePort
                page.showMessage(port < 0 ? qsTr("MSX mouse disconnected")
                                          : qsTr("MSX mouse connected to port %1").arg(port + 1))
            }
            page.restoreFocus()
        }
        onPopupClosed: page.restoreFocus()
    }

    Timer {
        id: messageTimer
        objectName: "sessionMessageTimer"
        interval: page.messageDuration
        onTriggered: {
            const restoreMouseHint = page.criticalMessage && display.pointerOwned
            page.clearMessage()
            if (restoreMouseHint)
                page.showMessage(display.mouseStatus)
        }
    }
}
