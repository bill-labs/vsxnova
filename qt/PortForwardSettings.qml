pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

SettingsFrame {
    id: rules
    objectName: "networkPortForwards"
    required property var forwards
    required property var saveForwards
    Accessible.role: Accessible.Grouping
    Accessible.name: heading.text

    function edit(index) {
        const rule = forwards[index]
        ruleEditor.ruleIndex = index
        ruleEditor.error = ""
        protocol.currentIndex = rule?.protocol === "udp" ? 1 : 0
        host.text = rule ? rule.host || "" : "127.0.0.1"
        hostPort.text = rule ? String(rule.hostPort) : ""
        guest.text = rule?.guest ?? ""
        guestPort.text = rule ? String(rule.guestPort) : ""
        ruleEditor.open()
    }

    function saveRule() {
        const rule = {
            protocol: protocol.currentText.toLowerCase(),
            host: host.text.trim(),
            hostPort: Number(hostPort.text),
            guest: guest.text.trim(),
            guestPort: Number(guestPort.text)
        }
        const next = forwards.slice()
        next.splice(ruleEditor.ruleIndex, ruleEditor.ruleIndex < next.length ? 1 : 0, rule)
        ruleEditor.error = saveForwards(next)
        if (!ruleEditor.error)
            ruleEditor.close()
    }

    Label {
        id: heading
        text: qsTr("Port forwarding")
        font.weight: Font.DemiBold
    }

    Repeater {
        model: rules.forwards
        delegate: RowLayout {
            id: row
            required property int index
            required property var modelData
            Layout.fillWidth: true

            ItemDelegate {
                objectName: "networkForward-" + row.index
                Layout.fillWidth: true
                Layout.minimumWidth: 0
                text: row.modelData.protocol.toUpperCase() + "  "
                    + (row.modelData.host || "0.0.0.0") + ":" + row.modelData.hostPort
                    + "  →  " + (row.modelData.guest || qsTr("First DHCP address")) + ":" + row.modelData.guestPort
                onClicked: rules.edit(row.index)
            }
            ActionButton {
                text: qsTr("Remove")
                onClicked: {
                    const next = rules.forwards.slice()
                    next.splice(row.index, 1)
                    rules.saveForwards(next)
                }
            }
        }
    }
    ActionButton {
        objectName: "addNetworkForward"
        text: qsTr("Add rule…")
        onClicked: rules.edit(rules.forwards.length)
    }

    ActionDialog {
        id: ruleEditor
        objectName: "networkForwardEditor"
        anchors.centerIn: Overlay.overlay
        width: Math.min(460, Overlay.overlay.width - 32)
        modal: true
        property int ruleIndex: 0
        property string error: ""
        title: ruleIndex < rules.forwards.length ? qsTr("Edit forwarding rule") : qsTr("Add forwarding rule")

        contentItem: GridLayout {
            columns: 2
            Label { text: qsTr("Protocol") }
            ComboBox {
                id: protocol
                objectName: "networkForwardProtocol"
                Layout.fillWidth: true
                Accessible.name: qsTr("Protocol")
                model: ["TCP", "UDP"]
            }
            Label { text: qsTr("Host IPv4 address") }
            TextField {
                id: host
                objectName: "networkForwardHost"
                Layout.fillWidth: true
                Accessible.name: qsTr("Host IPv4 address")
                placeholderText: qsTr("All interfaces")
                selectByMouse: true
            }
            Label { text: qsTr("Host port") }
            TextField {
                id: hostPort
                objectName: "networkForwardHostPort"
                Layout.fillWidth: true
                Accessible.name: qsTr("Host port")
                inputMethodHints: Qt.ImhDigitsOnly
                validator: IntValidator { bottom: 1; top: 65535 }
            }
            Label { text: qsTr("Guest IPv4 address") }
            TextField {
                id: guest
                objectName: "networkForwardGuest"
                Layout.fillWidth: true
                Accessible.name: qsTr("Guest IPv4 address")
                placeholderText: qsTr("First DHCP address")
                selectByMouse: true
            }
            Label { text: qsTr("Guest port") }
            TextField {
                id: guestPort
                objectName: "networkForwardGuestPort"
                Layout.fillWidth: true
                Accessible.name: qsTr("Guest port")
                inputMethodHints: Qt.ImhDigitsOnly
                validator: IntValidator { bottom: 1; top: 65535 }
            }
            Label {
                Layout.columnSpan: 2
                Layout.fillWidth: true
                visible: text.length > 0
                text: ruleEditor.error
                textFormat: Text.PlainText
                wrapMode: Text.Wrap
            }
        }
        footer: ActionButtonBox {
            ActionButton {
                text: qsTr("Save")
                objectName: "saveNetworkForward"
                enabled: hostPort.acceptableInput && guestPort.acceptableInput
                DialogButtonBox.buttonRole: DialogButtonBox.ActionRole
                onClicked: rules.saveRule()
            }
            standardButtons: DialogButtonBox.Cancel
            onRejected: ruleEditor.reject()
        }
    }
}
