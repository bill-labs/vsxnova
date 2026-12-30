import QtQuick
import QtQuick.Controls

Dialog {
    id: dialog

    header: Label {
        text: dialog.title
        visible: text.length > 0
        textFormat: Text.PlainText
        font.bold: true
        wrapMode: Text.Wrap
        padding: 12
    }
    footer: ActionButtonBox {}
}
