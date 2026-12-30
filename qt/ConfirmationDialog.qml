import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

ActionDialog {
    default property alias messages: body.data

    modal: true
    height: parent ? Math.min(implicitHeight, parent.height - 24) : implicitHeight
    contentItem: ScrollView {
        id: viewport
        implicitHeight: body.implicitHeight
        contentWidth: availableWidth
        clip: true

        ColumnLayout {
            id: body
            width: viewport.availableWidth
            spacing: 8
        }
    }
}
