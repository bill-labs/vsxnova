pragma ComponentBehavior: Bound

import QtQuick
import QtQuick.Controls
import QtQuick.Layouts

ColumnLayout {
    id: controls
    required property var parameters
    required property var definitions
    signal parameterEdited(string key, real value)

    Repeater {
        model: controls.definitions
        delegate: RowLayout {
            id: row
            required property var modelData
            readonly property int precision: modelData.wholeNumber ? 0 : 2
            readonly property int scale: modelData.wholeNumber ? 1 : 100
            Layout.fillWidth: true

            Label {
                Layout.fillWidth: true
                text: row.modelData.label
            }
            SpinBox {
                id: input
                objectName: row.modelData.key
                Accessible.name: row.modelData.label
                from: Math.round((row.modelData.minimum || 0) * row.scale)
                to: row.modelData.maximum * row.scale
                editable: true
                value: Math.round((Number(controls.parameters[row.modelData.key]) || 0) * row.scale)
                validator: DoubleValidator {
                    bottom: input.from / row.scale
                    top: row.modelData.maximum
                    decimals: row.precision
                    notation: DoubleValidator.StandardNotation
                    locale: input.locale.name
                }
                textFromValue: (value, locale) => Number(value / row.scale).toLocaleString(locale, "f", row.precision)
                valueFromText: (text, locale) => Math.round(Number.fromLocaleString(locale, text) * row.scale)
                onValueModified: controls.parameterEdited(row.modelData.key, value / row.scale)
            }
        }
    }
}
