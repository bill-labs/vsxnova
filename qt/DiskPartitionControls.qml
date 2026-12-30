pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

RowLayout {
    id: row
    required property var entry
    required property var formats
    property bool wholeDisk: false
    property int position: 0
    property bool canRemove: true
    signal changed(string field, var value)
    signal removeRequested()

    Layout.fillWidth: true
    spacing: 8

    Label {
        Layout.preferredWidth: row.wholeDisk ? 160 : 42
        text: row.wholeDisk ? qsTr("Whole disk") : row.entry.Number || row.position || qsTr("New")
    }
    Label {
        Layout.preferredWidth: 110
        visible: !row.wholeDisk && row.entry.Size > 0
        text: qsTr("%1 MiB").arg((row.entry.Size / 1048576).toLocaleString(Qt.locale(), 'f', 2))
    }
    SpinBox {
        Layout.preferredWidth: 110
        visible: !row.wholeDisk && !row.entry.Size
        enabled: !row.entry.Remove
        from: 1
        to: 2097151
        editable: true
        value: row.entry.SizeMiB || 32
        Accessible.name: qsTr("Partition size in MiB")
        onValueModified: row.changed("SizeMiB", value)
    }
    ComboBox {
        Layout.preferredWidth: 86
        enabled: !!row.entry.Format && !row.entry.Remove
        model: row.formats
        textRole: "label"
        valueRole: "value"
        currentIndex: model.findIndex(option => option.value === row.entry.FAT)
        displayText: row.entry.Format ? currentText : row.entry.ReadableFAT ? "FAT" + row.entry.FAT : qsTr("No FAT")
        Accessible.name: qsTr("File system")
        onActivated: row.changed("FAT", currentValue)
    }
    TextField {
        Layout.fillWidth: true
        Layout.minimumWidth: 60
        enabled: !!row.entry.Format && !row.entry.Remove
        text: row.entry.Label || ""
        placeholderText: qsTr("Volume label")
        Accessible.name: placeholderText
        onTextEdited: row.changed("Label", text)
    }
    CheckBox {
        text: qsTr("Format")
        enabled: !row.entry.Remove
        checked: !!row.entry.Format
        onToggled: {
            if (checked && !row.formats.some(option => option.value === row.entry.FAT)) {
                const fat16 = row.entry.Size > 4 * 1048576 && row.formats.some(option => option.value === 16)
                row.changed("FAT", fat16 ? 16 : 12)
            }
            row.changed("Format", checked)
        }
    }
    CheckBox {
        visible: !row.wholeDisk
        enabled: !row.entry.Remove
        text: qsTr("Active")
        checked: !!row.entry.Bootable
        onToggled: row.changed("Bootable", checked)
    }
    ActionButton {
        visible: row.canRemove
        text: row.entry.Remove ? qsTr("Undo") : qsTr("Remove")
        onClicked: row.removeRequested()
    }
}
