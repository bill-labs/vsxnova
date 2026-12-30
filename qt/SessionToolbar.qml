pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import "ControlColors.js" as ControlColors

ToolBar {
    id: toolbar

    required property bool paused
    required property bool fullscreen
    required property bool recording
    required property bool wavRecordingAvailable
    required property bool audioOutput
    required property bool canSkipBoot
    required property string machineName
    required property QtObject hintGroup
    property var videoStats: ({})

    signal pauseRequested()
    signal fullscreenRequested()
    signal recordingRequested()
    signal resetRequested(bool toBasic)
    signal stopRequested()
    signal popupClosed()

    readonly property bool popupOpen: confirmation.visible
    readonly property bool pointerOver: pointer.hovered
    readonly property string resetShortcut: "Ctrl+F11"

    function focusPause() {
        pauseButton.forceActiveFocus()
    }

    function closePopups() {
        confirmation.close()
    }

    function statNumber(key, digits) {
        const value = videoStats[key]
        return value === undefined ? "—" : Number(value).toLocaleString(Qt.locale(), "f", digits)
    }

    function confirm(powerOff) {
        confirmation.powerOff = powerOff
        skipBoot.checked = false
        confirmation.open()
    }

    objectName: "sessionToolbar"
    implicitHeight: 40
    padding: 4
    leftPadding: 9
    rightPadding: 9

    background: Rectangle {
        color: toolbar.palette.base
        Rectangle {
            anchors.bottom: parent.bottom
            width: parent.width
            height: 1
            color: ControlColors.divider(toolbar.palette.base, toolbar.palette.text)
        }
    }

    HoverHandler { id: pointer; parent: toolbar }

    contentItem: RowLayout {
        spacing: 3

        SessionButton {
            id: pauseButton
            objectName: "sessionPause"
            hintGroup: toolbar.hintGroup
            text: toolbar.paused ? qsTranslate("SessionPage", "Continue") : qsTranslate("Main", "Pause")
            shortcut: "Pause"
            symbol: toolbar.paused ? ToolbarIcon.Play : ToolbarIcon.SessionPause
            selected: toolbar.paused
            onClicked: toolbar.pauseRequested()
        }
        SessionButton {
            objectName: "sessionReset"
            hintGroup: toolbar.hintGroup
            text: qsTranslate("SessionPage", "Reset")
            shortcut: toolbar.resetShortcut
            symbol: ToolbarIcon.Restart
            onClicked: toolbar.confirm(false)
        }
        SessionButton {
            objectName: "sessionRecording"
            visible: toolbar.wavRecordingAvailable
            enabled: toolbar.audioOutput || toolbar.recording
            hintGroup: toolbar.hintGroup
            text: toolbar.recording ? qsTr("Stop recording") : qsTr("Record WAV")
            symbol: toolbar.recording ? ToolbarIcon.StopRecording : ToolbarIcon.Record
            selected: toolbar.recording
            onClicked: toolbar.recordingRequested()
        }

        Item { Layout.fillWidth: true }
        SessionStatusIcon {
            objectName: "sessionInfo"
            Layout.preferredWidth: 38
            Layout.preferredHeight: 36
            hintGroup: toolbar.hintGroup
            hintAbove: false
            symbol: ToolbarIcon.Info
            Accessible.name: qsTr("Emulator statistics")
            Accessible.description: description
            description: [
                qsTr("Renderer · %1").arg(toolbar.videoStats.renderer || "—"),
                qsTr("Process CPU (%) · %1").arg(toolbar.statNumber("cpu", 1)),
                qsTr("Skipped fields · %1").arg(toolbar.statNumber("missed", 0)),
                qsTr("Late fields · %1").arg(toolbar.statNumber("late", 0))
            ].join("\n")
        }
        SessionButton {
            objectName: "sessionFullscreen"
            hintGroup: toolbar.hintGroup
            text: toolbar.fullscreen ? qsTranslate("SessionPage", "Leave full screen") : qsTranslate("SessionPage", "Full screen")
            shortcut: "F11"
            symbol: toolbar.fullscreen ? ToolbarIcon.SessionWindowed : ToolbarIcon.SessionScreen
            onClicked: toolbar.fullscreenRequested()
        }
        Rectangle {
            Layout.leftMargin: 4
            Layout.rightMargin: 4
            Layout.preferredWidth: 1
            Layout.preferredHeight: 18
            color: ControlColors.divider(toolbar.palette.base, toolbar.palette.text)
        }
        SessionButton {
            objectName: "sessionPowerOff"
            hintGroup: toolbar.hintGroup
            text: qsTranslate("SessionPage", "Power off")
            symbol: ToolbarIcon.Power
            onClicked: toolbar.confirm(true)
        }
    }

    ConfirmationDialog {
        id: confirmation
        objectName: "sessionPowerConfirmation"
        property bool powerOff: false
        parent: Overlay.overlay
        anchors.centerIn: parent
        width: Math.min(parent.width - 24, 380)
        title: powerOff ? qsTr("Power off %1?").arg(toolbar.machineName)
                        : qsTr("Reset %1?").arg(toolbar.machineName)
        onOpened: cancelButton.forceActiveFocus()
        onClosed: toolbar.popupClosed()
        onAccepted: {
            if (powerOff)
                toolbar.stopRequested()
            else
                toolbar.resetRequested(skipBoot.checked)
        }

        Label {
            text: qsTr("Unsaved work in the machine will be lost.")
            wrapMode: Text.Wrap
            Layout.minimumWidth: 0
            Layout.fillWidth: true
        }
        CheckBox {
            id: skipBoot
            Layout.fillWidth: true
            text: qsTr("Skip DOS autoboot")
            visible: toolbar.canSkipBoot && !confirmation.powerOff
        }
        footer: ActionButtonBox {
            ActionButton {
                id: cancelButton
                text: qsTranslate("QPlatformTheme", "Cancel")
                DialogButtonBox.buttonRole: DialogButtonBox.RejectRole
            }
            ActionButton {
                text: confirmation.powerOff ? qsTranslate("SessionPage", "Power off") : qsTranslate("SessionPage", "Reset")
                DialogButtonBox.buttonRole: DialogButtonBox.AcceptRole
            }
        }
    }
}
