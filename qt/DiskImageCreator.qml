pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Dialogs
import QtQuick.Layouts

Window {
    id: creator
    objectName: "diskImageCreator"
    required property var localPath
    required property var fileUrl
    required property var createImage
    property url initialFolder
    property string floppyPath: ""
    property string hardPath: ""
    property int maxSizeMiB: 2097151
    property string suggestedPath: ""
    property bool floppyAllowed: true
    property bool hardAllowed: true
    property bool preferFAT12: false
    property bool canSaveToProfile: false
    property var formats: []
    property string formatHint: ""
    property var partitions: []
    property var wholeDisk: ({ Format: true, Label: "" })
    property string error: ""
    property bool busy: false
    readonly property bool hard: kind.currentValue === "hard"
    readonly property bool partitioned: partitions.length > 0
    readonly property int allocatedMiB: partitions.reduce((sum, part) => sum + part.SizeMiB, 0)
    readonly property int usedMiB: allocatedMiB + (partitioned ? (partitions.length > 4 ? partitions.length : 1) : 0)
    readonly property int remainingMiB: diskSize.value - allocatedMiB - (partitions.length >= 4 ? partitions.length + 1 : 1)
    readonly property var wholeDiskVolume: Object.assign({FAT: defaultFormat(diskSize.value)}, wholeDisk)
    readonly property bool smallFAT32: partitioned
        ? partitions.some(part => part.Format && part.FAT === 32 && part.SizeMiB < 33)
        : wholeDiskVolume.Format && wholeDiskVolume.FAT === 32 && diskSize.value < 33

    title: qsTr("Create disk image")
    modality: Qt.WindowModal
    width: 720
    height: (hard ? 410 : 202) + (canSaveToProfile ? 32 : 0)
    minimumWidth: 660
    minimumHeight: (hard ? 340 : 202) + (canSaveToProfile ? 32 : 0)
    color: colors.window
    SystemPalette { id: colors }

    function open() {
        if (busy)
            return
        error = ""
        saveToProfile.checked = false
        const fat16 = formats.some(option => option.value === 16)
        diskSize.value = fat16 && !preferFAT12 ? 64 : 16
        kind.currentIndex = 0
        suggestedPath = hard ? hardPath : floppyPath
        pathField.text = suggestedPath
        partitions = []
        wholeDisk = {Format: true, Label: ""}
        show()
    }

    function defaultFormat(sizeMiB) {
        if (preferFAT12 && sizeMiB <= 16)
            return 12
        if (sizeMiB >= 2048 && formats.some(option => option.value === 32))
            return 32
        return sizeMiB > 4 && formats.some(option => option.value === 16) ? 16 : 12
    }

    function addPartition() {
        const sizeMiB = Math.min(!preferFAT12 && formats.some(option => option.value === 16) ? 32 : 16, remainingMiB)
        partitions = [...partitions, {SizeMiB: sizeMiB, FAT: defaultFormat(sizeMiB), Format: true, Bootable: true, Label: ""}]
    }

    function destination() {
        const path = pathField.text.trim()
        if (path && initialFolder.toString() && !/[\\/:]/.test(path))
            return localPath(initialFolder) + "/" + path
        return path
    }

    function submit() {
        if (busy)
            return
        const plan = {Kind: hard ? "hard" : "floppy", SizeMiB: diskSize.value}
        if (hard) {
            if (partitioned)
                plan.Partitions = partitions
            else
                plan.WholeDisk = wholeDiskVolume
        }
        error = ""
        busy = true
        createImage(destination(), plan, result => {
            busy = false
            error = result.Error || ""
            if (!error)
                close()
        }, saveToProfile.checked)
    }

    onClosing: close => {
        if (busy)
            close.accepted = false
    }
    Shortcut { sequence: "Escape"; enabled: !creator.busy; onActivated: creator.close() }

    ColumnLayout {
        anchors.fill: parent
        anchors.margins: 16
        spacing: 9
        RowLayout {
            enabled: !creator.busy
            Label { text: qsTr("Image type") }
            ComboBox {
                id: kind
                Layout.fillWidth: true
                model: [creator.floppyAllowed ? {value: "floppy", label: qsTr("Floppy disk")} : null,
                        creator.hardAllowed ? {value: "hard", label: qsTr("Hard disk")} : null].filter(Boolean)
                textRole: "label"
                valueRole: "value"
                onActivated: {
                    const newPath = creator.hard ? creator.hardPath : creator.floppyPath
                    if (!pathField.text.trim() || pathField.text === creator.suggestedPath)
                        pathField.text = newPath
                    creator.suggestedPath = newPath
                }
            }
        }
        RowLayout {
            enabled: !creator.busy
            Label { text: qsTr("File") }
            TextField {
                id: pathField
                Layout.fillWidth: true
                objectName: "newDiskImagePath"
                selectByMouse: true
                Accessible.name: qsTr("File")
            }
            ActionButton {
                text: qsTr("Browse…")
                onClicked: {
                    picker.currentFolder = creator.initialFolder
                    const path = creator.destination()
                    picker.selectedFile = path ? creator.fileUrl(path) : ""
                    picker.open()
                }
            }
        }
        Label {
            visible: !creator.hard
            text: qsTr("720 KiB · FAT12")
        }
        CheckBox {
            id: saveToProfile
            visible: creator.canSaveToProfile
            enabled: !creator.busy
            text: qsTranslate("SessionWindow", "Save in machine profile")
        }
        RowLayout {
            visible: creator.hard
            enabled: !creator.busy
            Label { text: qsTr("Disk size (MiB)") }
            SpinBox { id: diskSize; from: 2; to: creator.maxSizeMiB; value: 64; editable: true }
            Label {
                visible: creator.partitioned
                Layout.fillWidth: true
                horizontalAlignment: Text.AlignRight
                color: creator.usedMiB > diskSize.value ? colors.highlight : colors.windowText
                text: creator.usedMiB > diskSize.value
                    ? qsTr("Partitions exceed the disk size by %1 MiB.").arg(creator.usedMiB - diskSize.value)
                    : qsTr("Free for partitions: %1 MiB").arg(diskSize.value - creator.usedMiB)
            }
        }
        ScrollView {
            id: table
            visible: creator.hard
            enabled: !creator.busy
            Layout.fillWidth: true
            Layout.fillHeight: true
            contentWidth: availableWidth
            clip: true
            ColumnLayout {
                width: table.availableWidth
                DiskPartitionControls {
                    objectName: "newWholeDisk"
                    visible: !creator.partitioned
                    wholeDisk: true
                    canRemove: false
                    entry: creator.wholeDiskVolume
                    formats: creator.formats
                    onChanged: (field, value) => creator.wholeDisk = Object.assign({}, creator.wholeDisk, {[field]: value})
                }
                Repeater {
                    objectName: "newDiskPartitions"
                    model: creator.partitions.length
                    delegate: DiskPartitionControls {
                        required property int index
                        entry: creator.partitions[index] || ({})
                        position: index + 1
                        formats: creator.formats
                        onChanged: (field, value) => creator.partitions = creator.partitions.map((part, i) =>
                            i === index ? Object.assign({}, part, {[field]: value}) : part)
                        onRemoveRequested: creator.partitions = creator.partitions.filter((_, i) => i !== index)
                    }
                }
            }
        }
        ActionButton {
            visible: creator.hard
            enabled: !creator.busy && creator.partitions.length < 256 && creator.remainingMiB > 0
            text: qsTr("+ Add partition")
            onClicked: creator.addPartition()
        }
        Label {
            Layout.fillWidth: true
            visible: creator.hard && text.length > 0
            wrapMode: Text.Wrap
            text: creator.smallFAT32 ? qsTr("FAT32 requires a volume of at least 33 MiB.") : creator.formatHint
        }
        Label {
            Layout.fillWidth: true
            visible: !!creator.error
            color: colors.windowText
            text: creator.error
            textFormat: Text.PlainText
            wrapMode: Text.Wrap
        }
        RowLayout {
            visible: creator.busy
            BusyIndicator { running: creator.busy; Layout.preferredWidth: 24; Layout.preferredHeight: 24 }
            Label { text: qsTr("Creating disk image…") }
        }
        ActionButtonBox {
            Layout.fillWidth: true
            onRejected: creator.close()
            ActionButton {
                text: qsTr("Cancel")
                enabled: !creator.busy
                DialogButtonBox.buttonRole: DialogButtonBox.RejectRole
            }
            ActionButton {
                objectName: "createDiskImage"
                text: qsTr("Create")
                DialogButtonBox.buttonRole: DialogButtonBox.AcceptRole
                enabled: !creator.busy && !!pathField.text.trim() && (!creator.hard || !creator.smallFAT32
                    && (!creator.partitioned || creator.usedMiB <= diskSize.value))
                onClicked: creator.submit()
            }
        }
    }
    FileDialog {
        id: picker
        parentWindow: creator
        title: creator.title
        currentFolder: creator.initialFolder
        fileMode: FileDialog.SaveFile
        options: FileDialog.DontConfirmOverwrite
        onAccepted: pathField.text = creator.localPath(selectedFile)
    }
}
