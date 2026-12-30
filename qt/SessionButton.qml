pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls

ToolbarButton {
    id: button

    required property QtObject hintGroup
    property bool hintAbove: false
    property bool hintEnabled: true
    property string hintText: shortcut ? qsTr("%1 · %2").arg(text).arg(shortcut) : text

    nativeToolTip: false
    implicitWidth: 38
    implicitHeight: 36
    glyphSize: 24
    focusPolicy: Qt.StrongFocus
    Accessible.description: hintText === text ? "" : hintText

    SessionToolTip {
        parent: button
        hintGroup: button.hintGroup
        above: button.hintAbove
        canShow: button.visible && button.enabled && button.hintEnabled && !button.down
        pointerOver: button.hovered
        keyboardFocus: button.visualFocus
        text: button.hintText
    }
}
