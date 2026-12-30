pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Dialogs
import QtQuick.Layouts

Window {
    id: editor
    objectName: "diskPartitionEditor"
    required property var localPath
    required property var inspectImage
    required property var editImage
    required property var cancelRead
    property url initialFolder
    property var formats: []
    property string formatHint: ""
    property string path: ""
    property string error: ""
    property var layout: null
    property var entries: []
    property var wholeDisk: ({Format: false})
    property bool reading: false
    property bool writing: false
    readonly property bool busy: reading || writing
    readonly property bool pathChanged: imagePathField.text !== path
    readonly property bool emptyLayout: !!layout && !entries.length
    readonly property bool formatWholeDisk: emptyLayout && wholeDisk.Format
    readonly property var pending: entries.filter(part => part.Format || part.Remove || !part.Size || part.Bootable !== part.OriginalBootable)
    readonly property var dataLoss: formatWholeDisk ? [qsTr("Format the whole disk as FAT%1").arg(wholeDisk.FAT)]
        : pending.filter(part => part.Size && (part.Remove || part.Format)).map(part => {
            if (part.Remove)
                return qsTr("Remove partition %1").arg(part.Number)
            if (part.Number)
                return qsTr("Format partition %1 as FAT%2").arg(part.Number).arg(part.FAT)
            return qsTr("Format the whole disk as FAT%1").arg(part.FAT)
        })

    title: qsTr("Disk partitions")
    width: 740
    height: 420
    minimumWidth: 670
    minimumHeight: 350
    modality: Qt.WindowModal
    color: colors.window
    SystemPalette { id: colors }

    function load(imagePath) {
        if (busy)
            return
        path = imagePath
        imagePathField.text = imagePath
        error = ""
        layout = null
        entries = []
        if (!imagePath)
            return
        reading = true
        inspectImage(imagePath, result => {
            reading = false
            if (result.Error) {
                error = result.Error
                return
            }
            layout = result.Layout
            wholeDisk = {
                Format: false,
                FAT: layout.Size > 4 * 1048576 && formats.some(option => option.value === 16) ? 16 : 12
            }
            entries = layout.Partitions.map(part => Object.assign({}, part, {
                OriginalBootable: part.Bootable
            }))
        })
    }

    function open(imagePath) {
        show()
        load(imagePath)
    }

    function addPartition() {
        const defaultFormat = formats.some(option => option.value === 16) ? 16 : 12
        entries = [...entries, {SizeMiB: defaultFormat === 12 ? 16 : 32, FAT: defaultFormat, Format: true, Bootable: true}]
    }

    function apply(confirmDevice) {
        if (busy || !layout || pathChanged)
            return
        const plan = {Revision: layout.Revision, ConfirmDevice: !!confirmDevice}
        if (formatWholeDisk)
            plan.WholeDisk = wholeDisk
        else
            plan.Partitions = pending
        error = ""
        writing = true
        editImage(path, plan, result => {
            writing = false
            error = result.Error || ""
            if (!error)
                close()
        })
    }

    onClosing: close => {
        if (writing)
            close.accepted = false
    }
    onVisibleChanged: {
        if (!visible && reading) {
            cancelRead()
            reading = false
        }
    }

    Shortcut { sequence: "Escape"; enabled: !editor.writing && !confirmation.visible; onActivated: editor.close() }

    ColumnLayout {
        anchors.fill: parent
        anchors.margins: 16
        spacing: 9
        RowLayout {
            enabled: !editor.busy
            TextField {
                id: imagePathField
                objectName: "diskPartitionImagePath"
                Layout.fillWidth: true
                placeholderText: qsTr("Disk image or device path")
                Accessible.name: placeholderText
                selectByMouse: true
                onAccepted: {
                    if (editor.pathChanged || !editor.layout)
                        editor.load(text)
                }
            }
            ActionButton {
                text: qsTr("Open")
                enabled: !!imagePathField.text && (editor.pathChanged || !editor.layout)
                onClicked: editor.load(imagePathField.text)
            }
            ActionButton { text: qsTr("Open image…"); onClicked: picker.open() }
        }
        Label {
            visible: !!editor.layout && !editor.pathChanged
            text: qsTr("Disk size: %1 MiB").arg((editor.layout?.Size / 1048576 || 0).toLocaleString(Qt.locale(), 'f', 2))
        }
        ScrollView {
            id: table
            enabled: !editor.busy && !editor.pathChanged
            Layout.fillWidth: true
            Layout.fillHeight: true
            contentWidth: availableWidth
            clip: true
            ColumnLayout {
                width: table.availableWidth
                DiskPartitionControls {
                    visible: editor.emptyLayout
                    wholeDisk: true
                    canRemove: false
                    entry: editor.wholeDisk
                    formats: editor.formats
                    onChanged: (field, value) => editor.wholeDisk = Object.assign({}, editor.wholeDisk, {[field]: value})
                }
                Repeater {
                    model: editor.entries.length
                    delegate: DiskPartitionControls {
                        required property int index
                        entry: editor.entries[index] || ({})
                        wholeDisk: !!entry.Size && !entry.Number
                        enabled: !!editor.layout
                        formats: editor.formats
                        canRemove: !!editor.layout?.CanRepartition
                        opacity: entry.Remove ? 0.55 : 1
                        onChanged: (field, value) => editor.entries = editor.entries.map((part, i) =>
                            i === index ? Object.assign({}, part, {[field]: value}) : part)
                        onRemoveRequested: {
                            editor.entries = entry.Size ? editor.entries.map((part, i) => i === index
                                ? Object.assign({}, part, {Remove: !part.Remove}) : part)
                                : editor.entries.filter((_, i) => i !== index)
                        }
                    }
                }
            }
        }
        ActionButton {
            visible: !!editor.layout?.CanRepartition
            enabled: !editor.busy && !editor.pathChanged && editor.entries.filter(part => !part.Remove).length < 4
            text: qsTr("+ Add partition")
            onClicked: editor.addPartition()
        }
        Label {
            Layout.fillWidth: true
            visible: !!editor.layout && text.length > 0
            wrapMode: Text.Wrap
            text: editor.formatHint
        }
        Label {
            Layout.fillWidth: true
            visible: !!editor.error
            text: editor.error
            textFormat: Text.PlainText
            wrapMode: Text.Wrap
        }
        RowLayout {
            visible: editor.busy
            BusyIndicator { running: editor.busy; Layout.preferredWidth: 24; Layout.preferredHeight: 24 }
            Label { text: editor.reading ? qsTr("Reading partition table…") : qsTr("Writing disk changes…") }
        }
        ActionButtonBox {
            Layout.fillWidth: true
            onRejected: editor.close()
            ActionButton {
                text: qsTr("Cancel")
                enabled: !editor.writing
                DialogButtonBox.buttonRole: DialogButtonBox.RejectRole
            }
            ActionButton {
                objectName: "applyDiskPartitions"
                text: qsTr("Apply")
                enabled: !editor.busy && !editor.pathChanged && (editor.formatWholeDisk || editor.pending.length > 0)
                DialogButtonBox.buttonRole: DialogButtonBox.AcceptRole
                onClicked: {
                    if (editor.layout?.Device || editor.dataLoss.length > 0)
                        confirmation.open()
                    else
                        editor.apply()
                }
            }
        }
    }
    ConfirmationDialog {
        id: confirmation
        objectName: "diskDataLossConfirmation"
        anchors.centerIn: Overlay.overlay
        width: Math.min(440, editor.width - 32)
        title: editor.layout?.Device ? qsTr("Write to the physical disk?") : qsTr("Apply destructive changes?")
        onOpened: cancelDataLoss.forceActiveFocus()
        Label {
            Layout.fillWidth: true
            text: editor.layout?.Device
                  ? qsTr("Changes will be written directly to %1. Existing data may become inaccessible.").arg(editor.path)
                  : qsTr("Files on the volumes listed below will be lost. The changes are written to the image immediately.")
            wrapMode: Text.Wrap
            Layout.minimumWidth: 0
        }
        Label {
            Layout.fillWidth: true
            Layout.minimumWidth: 0
            text: editor.dataLoss.join("\n")
            textFormat: Text.PlainText
            wrapMode: Text.Wrap
        }
        footer: ActionButtonBox {
            onRejected: confirmation.reject()
            ActionButton {
                id: cancelDataLoss
                text: qsTr("Cancel")
                DialogButtonBox.buttonRole: DialogButtonBox.RejectRole
            }
            ActionButton {
                objectName: "confirmDiskPartitionEdits"
                text: editor.layout?.Device ? qsTr("Write to disk") : qsTr("Apply and discard data")
                DialogButtonBox.buttonRole: DialogButtonBox.DestructiveRole
                onClicked: {
                    confirmation.close()
                    editor.apply(!!editor.layout?.Device)
                }
            }
        }
    }
    FileDialog {
        id: picker
        parentWindow: editor
        title: qsTr("Open disk image")
        currentFolder: editor.initialFolder
        onAccepted: editor.load(editor.localPath(selectedFile))
    }
}
