pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import VSXNova
import "ControlColors.js" as ControlColors

ToolBar {
    id: bar

    required property Machine backend
    required property var devices
    required property var midiMix
    required property var classroomLink
    required property var keyboardStatus
    required property string message
    required property bool criticalMessage
    required property string mouseStatus
    required property bool mouseAvailable
    required property int mousePort
    required property bool pointerOwned
    required property bool v9990Available
    required property bool v9990Selected
    required property bool v9990SquarePixels
    required property bool videoAutomatic
    required property QtObject hintGroup

    signal mediaAction(string action, var device, url source)
    signal midiRequested()
    signal mouseRequested()
    signal videoSourceRequested(bool v9990)
    signal v9990SquarePixelsRequested(bool enabled)
    signal videoAutomaticRequested(bool automatic)
    signal popupClosed()

    property DriveButton openDrive: null
    property bool mediaPending: false
    readonly property bool popupOpen: openDrive !== null || videoMenu.visible
    readonly property bool pointerOver: pointer.hovered
    readonly property bool messageHovered: messageHover.hovered && !!message
    readonly property bool dark: palette.base.hslLightness < 0.5
    readonly property color caution: dark ? "#f2c06f" : "#9b5b13"
    readonly property color critical: dark ? "#ff817c" : "#b42318"
    readonly property color connected: dark ? "#83d6af" : "#24704d"

    function closePopups() {
        if (openDrive)
            openDrive.closeMenu()
        videoMenu.close()
    }

    function mediaSymbol(device) {
        switch (device.Kind) {
        case "cassette": return ToolbarIcon.Cassette
        case "cartridge": return ToolbarIcon.Cartridge
        case "logical":
            return device.Source === "folder" || device.Source === "cwd"
                ? ToolbarIcon.SessionFolder : ToolbarIcon.SessionMedia
        default: return device.HardDisk ? ToolbarIcon.HardDisk : ToolbarIcon.SessionMedia
        }
    }

    function mediaLabel(device) {
        switch (device.Kind) {
        case "floppy": return qsTranslate("MachineSettings", "Floppy %1").arg(device.Index)
        case "cassette": return qsTranslate("DriveButton", "Cassette")
        case "cartridge": return qsTranslate("DriveButton", "Removable cartridge")
        default: return device.Label
        }
    }

    function classroomDescription() {
        const link = classroomLink
        const teacher = link.role === "teacher"
        if (!teacher && link.role !== "student")
            return ""
        const details = [qsTranslate("MachineFields", teacher ? "Teacher" : "Student")]
        switch (link.state) {
        case "listening":
            details.push(qsTr("Listening on %1").arg(link.address))
            break
        case "connected":
            details.push(qsTr("Connected to %1").arg(link.address))
            if (!teacher && !link.teacherPresent)
                details.push(qsTr("Teacher offline"))
            break
        case "connecting":
            details.push(qsTr("Connecting to %1").arg(link.address))
            break
        case "unreachable":
        case "disconnected":
            details.push(qsTr("Reconnecting to %1").arg(link.address))
            break
        case "refused":
            details.push(qsTr("Connection refused by %1").arg(link.address))
            break
        default:
            details.push(teacher ? qsTr("Listener not configured") : qsTr("Hub address not configured"))
        }
        if (teacher && (link.state === "connected" || link.state === "listening"))
            details.push(qsTr("%n student(s) connected", "", link.pupils))
        if (link.station > 0)
            details.push(qsTr("Station %1").arg(link.station))
        return details.join("\n")
    }

    objectName: "sessionStatus"
    implicitHeight: Math.max(28, row.implicitHeight + topPadding + bottomPadding)
    padding: 1
    leftPadding: 6
    rightPadding: 6

    background: Rectangle {
        color: bar.palette.base
        Rectangle { width: parent.width; height: 1; color: ControlColors.divider(bar.palette.base, bar.palette.text) }
    }

    HoverHandler { id: pointer; parent: bar }

    component StatusIcon: SessionStatusIcon {
        hintGroup: bar.hintGroup
    }

    component StatusButton: SessionButton {
        hintGroup: bar.hintGroup
        hintAbove: true
        implicitWidth: 28
        implicitHeight: 26
        glyphSize: 18
    }

    component VideoChoice: MenuItem {
        id: choice
        checkable: true
        autoExclusive: true
        Accessible.role: Accessible.RadioButton

        indicator: Item {
            implicitWidth: 18
            implicitHeight: 18
            x: choice.mirrored ? choice.width - choice.rightPadding - width : choice.leftPadding
            y: (choice.height - height) / 2

            Rectangle {
                anchors.centerIn: parent
                width: 14
                height: 14
                radius: 7
                color: "transparent"
                border.color: choice.palette.text

                Rectangle {
                    anchors.centerIn: parent
                    width: 6
                    height: 6
                    radius: 3
                    color: choice.palette.text
                    visible: choice.checked
                }
            }
        }
    }

    contentItem: RowLayout {
        id: row
        spacing: 2

        Repeater {
            model: bar.devices
            delegate: Loader {
                id: medium
                required property var modelData
                readonly property bool actionable: modelData.Kind !== "gap"
                sourceComponent: actionable ? controls : indicator

                Component {
                    id: controls
                    DriveButton {
                        id: drive
                        backend: bar.backend
                        device: medium.modelData
                        mediaPending: bar.mediaPending
                        enabled: !bar.mediaPending
                        symbol: bar.mediaSymbol(device)
                        text: bar.mediaLabel(device)
                        hintGroup: bar.hintGroup
                        objectName: "sessionMedia-" + device.Kind + device.Index
                        onActionRequested: (action, device, source) => bar.mediaAction(action, device, source)
                        onMenuOpenChanged: {
                            if (menuOpen)
                                bar.openDrive = drive
                            else if (bar.openDrive === drive)
                                bar.openDrive = null
                        }
                        onMenuClosed: bar.popupClosed()
                    }
                }
                Component {
                    id: indicator
                    StatusIcon {
                        readonly property var device: medium.modelData
                        objectName: "sessionMediaStatus-" + device.Kind + device.Index
                        symbol: bar.mediaSymbol(device)
                        description: [bar.mediaLabel(device), device.Path || (device.Kind === "gap"
                                      ? qsTr("Not configured") : qsTranslate("Main", "Empty")),
                                      device.ReadOnly ? qsTranslate("DriveButton", "Read-only") : ""].filter(Boolean).join("\n")
                        dimmed: !device.Path
                        locked: device.ReadOnly
                    }
                }
            }
        }
        Label {
            id: messageLabel
            objectName: "sessionStatusMessage"
            Layout.fillWidth: true
            Layout.minimumWidth: 0
            Layout.leftMargin: 6
            Layout.rightMargin: 6
            horizontalAlignment: Text.AlignHCenter
            text: bar.message.replace(/[\r\n]+/g, " ")
            color: bar.criticalMessage ? bar.critical : bar.palette.windowText
            textFormat: Text.PlainText
            elide: Text.ElideRight
            HoverHandler { id: messageHover }
            SessionToolTip {
                parent: messageLabel
                hintGroup: bar.hintGroup
                above: true
                canShow: messageLabel.visible && messageLabel.enabled && messageLabel.truncated
                pointerOver: messageHover.hovered
                text: bar.message
            }
        }
        StatusIcon {
            objectName: "sessionClassroomStatus"
            visible: !!bar.classroomLink.role
            symbol: bar.classroomLink.role === "teacher" ? ToolbarIcon.Teacher : ToolbarIcon.Student
            description: bar.classroomDescription()
            accent: {
                switch (bar.classroomLink.state) {
                case "connected":
                    if (bar.classroomLink.role === "student" && !bar.classroomLink.teacherPresent)
                        return bar.caution
                    return bar.connected
                case "listening":
                    return bar.connected
                case "refused":
                    return bar.critical
                case "offline":
                    return "transparent"
                default:
                    return bar.caution
                }
            }
        }
        StatusButton {
            id: videoButton
            objectName: "sessionVideoOutput"
            visible: bar.v9990Available
            symbol: bar.v9990Selected ? ToolbarIcon.VideoV9990 : ToolbarIcon.VideoV9958
            text: bar.v9990Selected ? "V9990" : "V9958"
            hintText: qsTr("Video output: %1").arg(text)
            hintEnabled: !videoMenu.visible
            selected: videoMenu.visible
            onClicked: videoMenu.open()

            Menu {
                id: videoMenu
                objectName: "sessionVideoMenu"
                width: Math.max(implicitWidth, squarePixelsItem.implicitWidth + leftPadding + rightPadding,
                                automaticVideoItem.implicitWidth + leftPadding + rightPadding)
                x: videoButton.width - width
                y: -height
                onClosed: bar.popupClosed()

                VideoChoice {
                    objectName: "sessionVideoV9958"
                    text: "V9958"
                    checked: !bar.v9990Selected
                    onTriggered: bar.videoSourceRequested(false)
                }
                VideoChoice {
                    objectName: "sessionVideoV9990"
                    text: "V9990"
                    checked: bar.v9990Selected
                    onTriggered: bar.videoSourceRequested(true)
                }
                MenuSeparator {}
                MenuItem {
                    id: squarePixelsItem
                    objectName: "sessionV9990SquarePixels"
                    text: qsTranslate("MachineFields", "Display square pixels")
                    checkable: true
                    checked: bar.v9990SquarePixels
                    onTriggered: {
                        checked = Qt.binding(() => bar.v9990SquarePixels)
                        bar.v9990SquarePixelsRequested(!bar.v9990SquarePixels)
                    }
                }
                MenuItem {
                    id: automaticVideoItem
                    objectName: "sessionVideoAutomatic"
                    text: qsTr("Automatic video switching")
                    checkable: true
                    checked: bar.videoAutomatic
                    onTriggered: bar.videoAutomaticRequested(!bar.videoAutomatic)
                }
            }
        }
        StatusButton {
            objectName: "sessionMIDI"
            visible: !!bar.midiMix.supportedModel
            text: bar.midiMix.munt ? "Munt" : bar.midiMix.fluidSynth ? "FluidSynth"
                                     : qsTranslate("SynthesizerWindow", "MIDI keyboard")
            symbol: ToolbarIcon.MIDI
            opacity: bar.midiMix.available && !bar.midiMix.muted ? 1 : 0.65
            hintText: {
                if (bar.midiMix.unsupported)
                    return text + "\n" + qsTranslate("SessionWindow", "This build has no FluidSynth support.")
                if (!bar.midiMix.available)
                    return text
                return [text, bar.midiMix.romDescription,
                        bar.midiMix.muted ? qsTr("Muted") : ""].filter(Boolean).join("\n")
            }
            onClicked: bar.midiRequested()
        }
        Control {
            id: keyboardIndicator
            objectName: "sessionKeyboardStatus"
            visible: bar.keyboardStatus.ready
            implicitWidth: 46
            implicitHeight: 24
            padding: 3
            hoverEnabled: true

            readonly property string sample: {
                const state = bar.keyboardStatus
                if (state.alternate) {
                    if (state.mode === "KANA")
                        return state.caps ? "アイウ" : "あいう"
                    if (state.mode === "RUS")
                        return state.caps ? "АБВ" : "абв"
                }
                return (state.caps ? "ABC" : "abc") + (state.mode === "CODE" && state.alternate ? "+" : "")
            }
            readonly property string description: {
                const state = bar.keyboardStatus
                const states = [qsTranslate("MachineFields", state.layout || ""),
                    state.caps ? qsTr("CAPS on") : qsTr("CAPS off")]
                switch (state.mode) {
                case "RUS": states.push(state.alternate ? qsTr("RUS on") : qsTr("RUS off")); break
                case "KANA": states.push(state.alternate ? qsTr("KANA on") : qsTr("KANA off")); break
                default: states.push(state.alternate ? qsTr("CODE held") : qsTr("CODE released"))
                }
                return states.filter(Boolean).join("\n")
            }

            Accessible.role: Accessible.StaticText
            Accessible.name: description

            contentItem: Rectangle {
                radius: 4
                color: keyboardIndicator.palette.button
                border.color: ControlColors.outline(color, keyboardIndicator.palette.buttonText)
                Text {
                    anchors.fill: parent
                    anchors.margins: 1
                    horizontalAlignment: Text.AlignHCenter
                    verticalAlignment: Text.AlignVCenter
                    text: keyboardIndicator.sample
                    color: keyboardIndicator.palette.buttonText
                    font.pixelSize: 13
                    font.weight: Font.DemiBold
                    fontSizeMode: Text.HorizontalFit
                    minimumPixelSize: 10
                    Accessible.ignored: true
                }
            }

            SessionToolTip {
                parent: keyboardIndicator
                hintGroup: bar.hintGroup
                above: true
                canShow: keyboardIndicator.visible && keyboardIndicator.enabled
                pointerOver: keyboardIndicator.hovered
                text: keyboardIndicator.description
            }
        }
        StatusButton {
            objectName: "sessionMouseStatus"
            visible: bar.mouseAvailable
            focusPolicy: Qt.TabFocus
            text: bar.mousePort < 0 ? qsTr("Connect MSX mouse")
                  : qsTr("Disconnect MSX mouse from port %1").arg(bar.mousePort + 1)
            hintText: [text, bar.mouseStatus].filter(Boolean).join("\n")
            symbol: ToolbarIcon.Pointer
            opacity: bar.mousePort >= 0 ? 1 : 0.65
            contentItem: SessionStatusIcon {
                symbol: ToolbarIcon.Pointer
                description: ""
                locked: bar.pointerOwned
                hoverEnabled: false
                Accessible.ignored: true
            }
            onClicked: bar.mouseRequested()
        }
    }
}
