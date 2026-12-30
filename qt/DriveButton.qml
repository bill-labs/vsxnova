pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import VSXNova

SessionButton {
    id: drive

    required property Machine backend
    required property var device
    property var tools: ({})
    property bool mediaPending: false
    readonly property bool menuOpen: mediaMenu.visible
    readonly property bool cassette: device.Kind === "cassette"
    readonly property bool cartridge: device.Kind === "cartridge"
    readonly property bool logical: device.Kind === "logical"
    readonly property bool folder: logical && device.Source === "folder"
    readonly property bool currentDirectory: logical && device.Source === "cwd"
    readonly property bool occupied: currentDirectory || !!device.Path

    function imageName(path) {
        return path ? (path.split(/[\\/]/).filter(Boolean).pop() || path) : qsTranslate("Main", "Empty")
    }

    signal actionRequested(string action, var device, url source)
    signal menuClosed()

    function closeMenu() {
        mediaMenu.close()
    }

    implicitWidth: 28
    implicitHeight: 26
    glyphSize: 18
    hintAbove: true
    hintEnabled: !menuOpen
    hintText: [text, currentDirectory ? qsTranslate("MachineFields", "Current directory") : imageName(device.Path),
              device.Partition ? qsTranslate("SessionStatusBar", "Partition %1").arg(device.Partition) : "",
              device.ReadOnly ? qsTr("Read-only")
              : !folder && !cartridge && device.Path ? qsTranslate("MachineSettings", "Writable") : ""].filter(Boolean).join(" · ")

    contentItem: Item {
        SessionStatusIcon {
            anchors.centerIn: parent
            symbol: drive.symbol
            description: ""
            glyphSize: drive.glyphSize
            locked: !!drive.device.ReadOnly
            dimmed: !drive.occupied
            hoverEnabled: false
            Accessible.ignored: true
        }
    }

    onClicked: mediaMenu.open()

    DropArea {
        anchors.fill: parent
        enabled: !drive.logical || drive.device.Source === "image"
        onEntered: drag => {
            drag.accepted = drag.hasUrls && drag.urls.length === 1 && !!(drag.supportedActions & Qt.CopyAction)
        }
        onDropped: drop => {
            if (drop.hasUrls && drop.urls.length === 1 && (drop.supportedActions & Qt.CopyAction)) {
                drop.accept(Qt.CopyAction)
                drive.actionRequested("drop", drive.device, drop.urls[0])
            }
        }
    }

    Menu {
        id: mediaMenu
        objectName: "sessionMediaMenu"
        width: Math.max(implicitWidth, Math.max(insertMedia.implicitWidth, protectedImage.visible ? protectedImage.implicitWidth : 0,
                                                nextorTools.visible ? nextorTools.implicitWidth : 0,
                                                cpmDisk.visible ? cpmDisk.implicitWidth : 0,
                                                internetTools.visible ? internetTools.implicitWidth : 0,
                                                chooseFolder.visible ? chooseFolder.implicitWidth : 0,
                                                chooseCurrent.visible ? chooseCurrent.implicitWidth : 0,
                                                openFolder.visible ? openFolder.implicitWidth : 0, eject.implicitWidth) + leftPadding + rightPadding)
        y: -height
        x: 0
        onAboutToShow: {
            if (drive.device.Kind === "floppy")
                drive.tools = drive.backend.media("floppy-tools", "floppy", drive.device.Index, "", false, 0, false).Tools || {}
        }
        onClosed: drive.menuClosed()

        MenuItem {
            id: chooseFolder
            visible: drive.logical
            height: visible ? implicitHeight : 0
            text: qsTranslate("MachineSettings", "Folder…")
            onTriggered: drive.actionRequested("pick-folder", drive.device, "")
        }
        MenuItem {
            id: insertMedia
            enabled: !drive.mediaPending
            text: drive.logical ? qsTranslate("MachineSettings", "Disk image…")
                  : drive.cartridge ? qsTr("Choose cartridge…")
                  : drive.cassette ? qsTr("Insert cassette…") : qsTr("Insert image…")
            onTriggered: drive.actionRequested("pick", drive.device, "")
        }
        MenuItem {
            id: protectedImage
            visible: !drive.cassette && !drive.cartridge
            height: visible ? implicitHeight : 0
            text: qsTr("Insert write-protected image…")
            onTriggered: drive.actionRequested("pick-protected", drive.device, "")
        }
        component ToolDisk: MenuItem {
            required property string imageKey
            readonly property string path: drive.tools[imageKey] || ""
            visible: drive.tools[imageKey] !== undefined
            height: visible ? implicitHeight : 0
            enabled: !!path && !drive.mediaPending
            onTriggered: drive.actionRequested("insert", drive.device, drive.backend.folderUrl(path))
        }
        ToolDisk {
            id: nextorTools
            imageKey: "Nextor"
            text: qsTr("Nextor utilities")
        }
        ToolDisk {
            id: cpmDisk
            imageKey: "CPM"
            text: qsTr("CP/M teacher disk")
        }
        ToolDisk {
            id: internetTools
            imageKey: "Internet"
            text: qsTr("Internet utilities")
        }
        MenuItem {
            id: chooseCurrent
            visible: drive.logical
            height: visible ? implicitHeight : 0
            enabled: !drive.currentDirectory
            text: qsTranslate("MachineFields", "Current directory")
            onTriggered: drive.actionRequested("current-directory", drive.device, "")
        }
        MenuSeparator {
            visible: drive.logical
            height: visible ? implicitHeight : 0
        }
        MenuItem {
            id: openFolder
            visible: drive.folder
            height: visible ? implicitHeight : 0
            text: qsTr("Open folder")
            onTriggered: drive.actionRequested("open-folder", drive.device, "")
        }
        MenuItem {
            visible: drive.device.Kind === "floppy"
            height: visible ? implicitHeight : 0
            text: qsTr("New image…")
            onTriggered: drive.actionRequested("create", drive.device, "")
        }
        MenuItem {
            id: rewind
            visible: drive.cassette
            height: visible ? implicitHeight : 0
            enabled: !!drive.device.Path
            text: qsTr("Rewind tape")
            onTriggered: drive.actionRequested("rewind", drive.device, "")
        }
        MenuItem {
            id: eject
            text: qsTranslate("Main", "Eject")
            enabled: drive.occupied
            onTriggered: drive.actionRequested("eject", drive.device, "")
        }
    }
}
