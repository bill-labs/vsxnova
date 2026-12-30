cmake_minimum_required(VERSION 3.21)
project(VSXNovaQt LANGUAGES C CXX)

find_package(Qt6 6.5 REQUIRED COMPONENTS Quick QuickControls2 Multimedia LinguistTools Widgets)
# Qt before 6.10 can export GuiPrivate from Gui itself.
if(NOT TARGET Qt6::GuiPrivate)
    find_package(Qt6 ${Qt6_VERSION} EXACT QUIET OPTIONAL_COMPONENTS GuiPrivate)
endif()
if(NOT TARGET Qt6::GuiPrivate)
    message(FATAL_ERROR "VSXNova needs the Qt GUI private development files for Qt ${Qt6_VERSION}. Install the matching Qt Base private development package.")
endif()
qt_standard_project_setup(REQUIRES 6.5)

set(VSXNOVA_OUTPUT "${CMAKE_CURRENT_BINARY_DIR}" CACHE PATH "Directory with the Go library and executable")
add_library(msx_go SHARED IMPORTED)
if(WIN32)
    set_target_properties(msx_go PROPERTIES IMPORTED_LOCATION "${VSXNOVA_OUTPUT}/libvsxnova-qt.dll"
        IMPORTED_IMPLIB "${VSXNOVA_OUTPUT}/libvsxnova-qt.dll.a")
elseif(APPLE)
    set_target_properties(msx_go PROPERTIES IMPORTED_LOCATION "${VSXNOVA_OUTPUT}/libvsxnova-qt.dylib")
else()
    set_target_properties(msx_go PROPERTIES IMPORTED_LOCATION "${VSXNOVA_OUTPUT}/libvsxnova-qt.so"
        IMPORTED_NO_SONAME TRUE)
endif()

qt_add_executable(vsxnova-qt main.cpp pointer_capture.cpp gamepad_input.cpp guest_playback.cpp guest_playback.h host_layout.cpp host_layout.h)
# Shared Qt installations load QML plugins at runtime from the system QML path.
if(QT6_IS_SHARED_LIBS_BUILD)
    set_property(TARGET vsxnova-qt PROPERTY QT_QML_MODULE_NO_IMPORT_SCAN TRUE)
endif()
target_compile_features(vsxnova-qt PRIVATE cxx_std_17)
target_include_directories(vsxnova-qt PRIVATE "${VSXNOVA_OUTPUT}")
target_link_libraries(vsxnova-qt PRIVATE msx_go Qt6::Quick Qt6::QuickControls2 Qt6::Multimedia Qt6::Widgets)
find_package(PkgConfig REQUIRED)
pkg_check_modules(SDL3Gamepad REQUIRED IMPORTED_TARGET sdl3>=3.2)
target_include_directories(vsxnova-qt PRIVATE "${CMAKE_CURRENT_BINARY_DIR}")
target_link_libraries(vsxnova-qt PRIVATE Qt6::GuiPrivate PkgConfig::SDL3Gamepad)
set_target_properties(vsxnova-qt PROPERTIES
    RUNTIME_OUTPUT_DIRECTORY "${VSXNOVA_OUTPUT}")
if(APPLE)
    set_target_properties(vsxnova-qt PROPERTIES MACOSX_BUNDLE TRUE OUTPUT_NAME VSXNova
        MACOSX_BUNDLE_GUI_IDENTIFIER info.one-one.vsxnova INSTALL_RPATH "@executable_path/../Frameworks")
elseif(WIN32)
    set_target_properties(vsxnova-qt PROPERTIES WIN32_EXECUTABLE TRUE)
else()
    set_target_properties(vsxnova-qt PROPERTIES BUILD_WITH_INSTALL_RPATH TRUE INSTALL_RPATH "$ORIGIN")
endif()

if(CMAKE_SYSTEM_NAME STREQUAL "Linux")
    configure_file(launcher.desktop.in "${VSXNOVA_OUTPUT}/info.one-one.vsxnova-qt.desktop" @ONLY)
    pkg_check_modules(XkbTracking REQUIRED IMPORTED_TARGET x11 xkbcommon)
    pkg_check_modules(WaylandClient REQUIRED IMPORTED_TARGET wayland-client)
    pkg_check_modules(WaylandProtocols REQUIRED wayland-protocols)
    pkg_get_variable(WAYLAND_PROTOCOLS wayland-protocols pkgdatadir)
    find_program(WAYLAND_SCANNER wayland-scanner REQUIRED)
    target_link_libraries(vsxnova-qt PRIVATE PkgConfig::XkbTracking PkgConfig::WaylandClient)
    # The pointer protocols supply relative motion and confinement for QWindow.
    foreach(protocol IN ITEMS pointer-constraints relative-pointer)
    set(xml "${WAYLAND_PROTOCOLS}/unstable/${protocol}/${protocol}-unstable-v1.xml")
    set(header "${CMAKE_CURRENT_BINARY_DIR}/${protocol}-client-protocol.h")
    set(source "${CMAKE_CURRENT_BINARY_DIR}/${protocol}-protocol.c")
    add_custom_command(
        OUTPUT "${header}" "${source}"
        COMMAND "${WAYLAND_SCANNER}" client-header "${xml}" "${header}"
        COMMAND "${WAYLAND_SCANNER}" private-code "${xml}" "${source}"
        DEPENDS "${xml}"
        VERBATIM)
    target_sources(vsxnova-qt PRIVATE "${header}" "${source}")
    endforeach()
endif()

set(interface_files Main.qml ROMDownload.qml SessionWindow.qml SessionPage.qml SessionToolbar.qml SessionStatusBar.qml DriveButton.qml MachinePage.qml MachineSettings.qml MachineField.qml RegionSettings.qml KeyboardDiagram.qml DiskImageCreator.qml DiskPartitionEditor.qml DiskPartitionControls.qml DiskVolumePicker.qml TimeZonePicker.qml MachineArt.qml
    SettingsFrame.qml SettingsGroup.qml SettingsWindow.qml InputPortSettings.qml PortForwardSettings.qml MidiMixControls.qml EffectParameterFields.qml ReverbControls.qml ChorusControls.qml MidiQualityControls.qml MidiDiagnostics.qml
    SoundFontSettings.qml SessionSoundFonts.qml SynthesizerWindow.qml MidiPresetBrowser.qml PresetSettingsWindow.qml MidiKeyboard.qml
    ToolbarIcon.qml ToolbarButton.qml ActionButton.qml ActionButtonBox.qml ActionDialog.qml ConfirmationDialog.qml SessionButton.qml SessionStatusIcon.qml SessionToolTip.qml)
qt_add_resources(vsxnova-qt "interface" PREFIX "/" FILES ${interface_files} ControlColors.js art/machines.png art/devices.png
    art/toolbar-icons.png art/session-icons.png art/status-devices.png art/cartridge-icon.png)

qt_add_translations(vsxnova-qt
    RESOURCE_PREFIX "/i18n"
    SOURCES main.cpp ${interface_files}
    TS_FILES
        i18n/vsxnova_be.ts
        i18n/vsxnova_de.ts
        i18n/vsxnova_fr.ts
        i18n/vsxnova_it.ts
        i18n/vsxnova_ru.ts
        i18n/vsxnova_uk.ts)
