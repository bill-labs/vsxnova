pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts
import "ControlColors.js" as ControlColors

ColumnLayout {
    id: panel
    required property var backend
    required property var ports
    required property var changePort

    property int testingPort: -1
    property int keysDown: 0
    property int mouseSwitches: 0
    readonly property var report: {
        if (testingPort < 0)
            return { Mode: "off", State: 0 }
        // Reevaluate when a controller changes its switch state or connects.
        const revision = backend.inputTestRevision
        return backend.testInputPort(ports[0]?.Value || "auto", ports[1]?.Value || "auto", testingPort)
    }
    readonly property int switches: {
        if (report.Mode === "keypad")
            return (keysDown & 15) | (keysDown & 48 ? 16 : 0) | (keysDown & 64 ? 32 : 0)
        if (report.Mode === "mouse")
            return mouseSwitches
        return report.State
    }

    spacing: 12
    SystemPalette { id: colors }

    function stopTest() {
        testingPort = -1
    }

    function choices(field) {
        if (!field)
            return []
        const devices = field.Choices.map(entry => ({
            Value: entry.Value, Label: qsTranslate("MachineFields", entry.Label)
        })).concat(backend.controllers)
        if (field.Value.startsWith("sdl:") && !devices.some(entry => entry.Value === field.Value)) {
            devices.push({
                Value: field.Value,
                Label: qsTr("%1 (disconnected)").arg(field.DeviceName || qsTr("Saved controller"))
            })
        }
        return devices
    }

    function keypadSwitch(key) {
        switch (key) {
        case Qt.Key_8: case Qt.Key_Up: return 1
        case Qt.Key_2: case Qt.Key_Down: return 2
        case Qt.Key_4: case Qt.Key_Left: return 4
        case Qt.Key_6: case Qt.Key_Right: return 8
        case Qt.Key_0: case Qt.Key_Insert: return 16
        case Qt.Key_5: case Qt.Key_Clear: return 32
        case Qt.Key_Period: case Qt.Key_Comma: case Qt.Key_Delete: return 64
        default: return 0
        }
    }

    function keypadEvent(event, pressed) {
        if (report.Mode !== "keypad" || !(event.modifiers & Qt.KeypadModifier))
            return
        const key = keypadSwitch(event.key)
        if (key) {
            keysDown = pressed ? keysDown | key : keysDown & ~key
            event.accepted = true
        }
    }

    onTestingPortChanged: {
        keysDown = 0
        mouseSwitches = 0
        backend.setInputPortTesting(testingPort >= 0)
    }
    onVisibleChanged: {
        if (!visible)
            stopTest()
    }
    onReportChanged: {
        if (report.Mode !== "keypad")
            keysDown = 0
        if (report.Mode !== "mouse")
            mouseSwitches = 0
    }

    Repeater {
        model: panel.ports
        delegate: RowLayout {
            id: portRow
            required property int index
            required property var modelData
            readonly property string portLabel: qsTr("Port %1").arg(index + 1)
            Layout.fillWidth: true
            spacing: 10

            Label {
                text: portRow.portLabel
                Layout.preferredWidth: 155
            }
            ComboBox {
                objectName: "machineField-port-" + (portRow.index + 1)
                Layout.fillWidth: true
                Layout.minimumWidth: 0
                Accessible.name: portRow.portLabel
                textRole: "Label"
                valueRole: "Value"
                model: panel.choices(portRow.modelData)
                currentIndex: model.findIndex(entry => entry.Value === portRow.modelData?.Value)
                onActivated: {
                    const device = currentValue
                    const name = currentText
                    currentIndex = Qt.binding(() => model.findIndex(entry => entry.Value === portRow.modelData?.Value))
                    panel.changePort(portRow.modelData.Key, device, name)
                }
            }
            ActionButton {
                objectName: "testInputPort-" + (portRow.index + 1)
                text: qsTr("Test")
                Accessible.name: qsTr("Test port %1").arg(portRow.index + 1)
                enabled: !!portRow.modelData && portRow.modelData.Value !== "off"
                highlighted: panel.testingPort === portRow.index
                onClicked: {
                    panel.testingPort = highlighted ? -1 : portRow.index
                    if (panel.testingPort >= 0)
                        testArea.forceActiveFocus()
                }
            }
        }
    }

    Label {
        Layout.fillWidth: true
        visible: panel.ports.some(port => port?.Value === "auto")
        text: qsTr("Automatic ports use available gamepads. Port 1 in Automatic mode uses the numeric keypad when no gamepad is assigned and the keypad is free.")
        wrapMode: Text.Wrap
    }

    Label {
        Layout.fillWidth: true
        visible: panel.backend.controllers.length === 0
        text: panel.backend.gamepadsSupported ? qsTr("No gamepads connected") : qsTr("Gamepad input is unavailable")
        wrapMode: Text.Wrap
    }

    FocusScope {
        id: testArea
        objectName: "inputPortTest"
        Layout.fillWidth: true
        implicitHeight: testContent.implicitHeight + 18
        visible: panel.testingPort >= 0
        activeFocusOnTab: true
        onActiveFocusChanged: {
            if (!activeFocus)
                panel.keysDown = 0
        }
        Keys.onPressed: event => panel.keypadEvent(event, true)
        Keys.onReleased: event => panel.keypadEvent(event, false)

        Rectangle {
            anchors.fill: parent
            radius: 6
            color: colors.base
            border.color: testArea.activeFocus ? colors.highlight : ControlColors.outline(color, colors.text)
        }
        ColumnLayout {
            id: testContent
            anchors.fill: parent
            anchors.margins: 9

            Label {
                Layout.fillWidth: true
                wrapMode: Text.Wrap
                text: {
                    switch (panel.report.Mode) {
                    case "gamepad": return qsTr("Move the D-pad or left stick. Press the bottom and right face buttons for A and B.")
                    case "keypad": return qsTr("Use 8, 2, 4 and 6 to move, 0 or 5 for A, and the decimal key for B.")
                    case "mouse": return qsTr("Press the left or right mouse button here to test A and B.")
                    case "disconnected": return qsTr("Connect the selected controller to test this port.")
                    default: return qsTr("This port has no input device.")
                    }
                }
            }
            RowLayout {
                visible: ["gamepad", "keypad", "mouse"].includes(panel.report.Mode)
                Repeater {
                    model: [
                        { label: "↑", name: qsTr("Up"), bit: 1 },
                        { label: "↓", name: qsTr("Down"), bit: 2 },
                        { label: "←", name: qsTr("Left"), bit: 4 },
                        { label: "→", name: qsTr("Right"), bit: 8 },
                        { label: "A", name: qsTr("Trigger A"), bit: 16 },
                        { label: "B", name: qsTr("Trigger B"), bit: 32 }
                    ]
                    delegate: Label {
                        id: indicator
                        required property var modelData
                        readonly property bool pressed: (panel.switches & modelData.bit) !== 0
                        visible: panel.report.Mode !== "mouse" || modelData.bit >= 16
                        Layout.preferredWidth: 31
                        Layout.preferredHeight: 26
                        horizontalAlignment: Text.AlignHCenter
                        verticalAlignment: Text.AlignVCenter
                        text: modelData.label
                        Accessible.name: modelData.name
                        color: pressed ? palette.highlightedText : palette.text
                        background: Rectangle {
                            radius: 4
                            color: indicator.pressed ? indicator.palette.highlight : indicator.palette.window
                        }
                    }
                }
            }
        }
        MouseArea {
            anchors.fill: parent
            visible: panel.report.Mode === "mouse" || panel.report.Mode === "keypad"
            acceptedButtons: panel.report.Mode === "mouse" ? Qt.LeftButton | Qt.RightButton : Qt.LeftButton
            onPressed: testArea.forceActiveFocus()
            onPressedButtonsChanged: {
                if (panel.report.Mode === "mouse")
                    panel.mouseSwitches = (pressedButtons & Qt.LeftButton ? 16 : 0) | (pressedButtons & Qt.RightButton ? 32 : 0)
            }
            onCanceled: panel.mouseSwitches = 0
        }
    }
}
