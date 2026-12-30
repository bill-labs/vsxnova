pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

ActionDialog {
    id: partitionPicker
    anchors.centerIn: Overlay.overlay
    modal: true
    title: qsTranslate("MachineSettings", "Choose a partition")
    property string imagePath: ""
    property var partitions: []
    property int selectedIndex: -1
    signal partitionChosen(int number)
    onAccepted: {
        const selected = partitions[selectedIndex]
        if (selected && !selected.Error)
            partitionChosen(selected.Number)
    }
    function partitionSize(size) {
        if (size >= 1073741824)
            return qsTranslate("MachineSettings", "%1 GiB").arg((size / 1073741824).toLocaleString(Qt.locale(), 'f', 1))
        if (size >= 1048576)
            return qsTranslate("MachineSettings", "%1 MiB").arg((size / 1048576).toLocaleString(Qt.locale(), 'f', 1))
        return qsTranslate("MachineSettings", "%1 KiB").arg((size / 1024).toLocaleString(Qt.locale(), 'f', 0))
    }

    contentItem: ColumnLayout {
        spacing: 8
        Label {
            Layout.fillWidth: true
            elide: Text.ElideMiddle
            textFormat: Text.PlainText
            text: partitionPicker.imagePath
        }
        Label {
            Layout.fillWidth: true
            visible: partitionPicker.selectedIndex < 0
            wrapMode: Text.Wrap
            text: qsTranslate("MachineSettings", "The image has no readable FAT volumes.")
        }
        ListView {
            Layout.fillWidth: true
            Layout.preferredHeight: Math.min(contentHeight, 270)
            clip: true
            model: partitionPicker.partitions
            ScrollBar.vertical: ScrollBar {}
            delegate: ColumnLayout {
                id: entry
                required property var modelData
                required property int index
                width: ListView.view.width
                spacing: 0
                RadioDelegate {
                    Layout.fillWidth: true
                    enabled: !entry.modelData.Error
                    checked: partitionPicker.selectedIndex === entry.index
                    text: qsTranslate("MachineSettings", "Partition %1 · %2").arg(entry.modelData.Number)
                        .arg(partitionPicker.partitionSize(entry.modelData.Size))
                    onClicked: partitionPicker.selectedIndex = entry.index
                }
                Label {
                    Layout.fillWidth: true
                    Layout.leftMargin: 12
                    Layout.bottomMargin: 4
                    visible: !!entry.modelData.Error
                    text: entry.modelData.Error || ""
                    textFormat: Text.PlainText
                    wrapMode: Text.Wrap
                }
            }
        }
    }
    footer: ActionButtonBox {
        ActionButton {
            text: qsTranslate("MachineSettings", "Connect")
            enabled: partitionPicker.selectedIndex >= 0
            DialogButtonBox.buttonRole: DialogButtonBox.AcceptRole
        }
        standardButtons: DialogButtonBox.Cancel
    }
}
