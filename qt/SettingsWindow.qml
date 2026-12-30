pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

ApplicationWindow {
    id: settings
    property alias body: form.contentItem
    property bool confirmChanges: false
    property bool canConfirm: true
    property string dismissText: confirmChanges ? qsTranslate("QPlatformTheme", "Cancel") : qsTranslate("QPlatformTheme", "Close")
    property string dismissObjectName: "closeSettingsWindow"
    property string confirmObjectName: "confirmSettingsWindow"
    property alias dismissButton: dismiss
    readonly property real preferredHeight: content.implicitHeight + 2 * content.anchors.margins
    signal opening()
    signal confirmed()

    flags: Qt.Dialog | Qt.WindowTitleHint | Qt.WindowSystemMenuHint | Qt.WindowCloseButtonHint
    modality: Qt.WindowModal
    width: 560
    height: 360
    minimumWidth: 460
    minimumHeight: 260
    font.pixelSize: 14

    function open() {
        if (!visible)
            opening()
        show()
        raise()
        requestActivate()
    }

    Shortcut {
        sequence: "Escape"
        onActivated: settings.close()
    }

    ColumnLayout {
        id: content
        anchors.fill: parent
        anchors.margins: 16
        spacing: 12

        Pane {
            id: form
            Layout.fillWidth: true
            Layout.fillHeight: true
            padding: 0
            background: null
        }

        RowLayout {
            Layout.alignment: Qt.AlignRight
            spacing: 8
            ActionButton {
                id: dismiss
                objectName: settings.dismissObjectName
                text: settings.dismissText
                onClicked: settings.close()
            }
            ActionButton {
                objectName: settings.confirmObjectName
                visible: settings.confirmChanges
                enabled: settings.canConfirm
                text: qsTranslate("QPlatformTheme", "OK")
                highlighted: true
                onClicked: settings.confirmed()
            }
        }
    }
}
