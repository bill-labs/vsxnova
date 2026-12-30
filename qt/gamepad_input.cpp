#include "gamepad_input.h"

#include "libvsxnova-qt.h"

#include <SDL3/SDL.h>
#include <QCryptographicHash>
#include <QTimer>
#include <algorithm>
#include <map>
#include <utility>

namespace {
constexpr std::array buttons = {
    std::pair{SDL_GAMEPAD_BUTTON_SOUTH, MSX_PAD_A},
    std::pair{SDL_GAMEPAD_BUTTON_EAST, MSX_PAD_B},
    std::pair{SDL_GAMEPAD_BUTTON_DPAD_UP, MSX_PAD_UP},
    std::pair{SDL_GAMEPAD_BUTTON_DPAD_DOWN, MSX_PAD_DOWN},
    std::pair{SDL_GAMEPAD_BUTTON_DPAD_LEFT, MSX_PAD_LEFT},
    std::pair{SDL_GAMEPAD_BUTTON_DPAD_RIGHT, MSX_PAD_RIGHT},
};
constexpr std::array axes = {SDL_GAMEPAD_AXIS_LEFTX, SDL_GAMEPAD_AXIS_LEFTY};
constexpr int guestInterval = 4;
constexpr int testInterval = 16;
constexpr int idleInterval = 100;
using Routes = std::array<SDL_JoystickID, 2>;

struct Pad {
    SDL_Gamepad *device;
    QString key, name;
    uint8_t pressed = 0;
    std::array<int8_t, axes.size()> directions{};

    uint8_t switches() const
    {
        return pressed | (directions[0] < 0 ? MSX_PAD_LEFT : directions[0] > 0 ? MSX_PAD_RIGHT : 0)
                       | (directions[1] < 0 ? MSX_PAD_UP : directions[1] > 0 ? MSX_PAD_DOWN : 0);
    }

    bool hasControls() const
    {
        return std::any_of(buttons.begin(), buttons.end(), [this](auto button) {
            return SDL_GamepadHasButton(device, button.first);
        }) || std::any_of(axes.begin(), axes.end(), [this](auto axis) {
            return SDL_GamepadHasAxis(device, axis);
        });
    }

    void refreshName()
    {
        name = QString::fromUtf8(SDL_GetGamepadName(device));
        if (name.isEmpty())
            name = QStringLiteral("Gamepad");
    }

    void sample()
    {
        pressed = 0;
        for (const auto &[button, bit] : buttons) {
            if (SDL_GetGamepadButton(device, button))
                pressed |= bit;
        }
        for (unsigned index = 0; index < axes.size(); ++index)
            directions[index] = msxGamepadAxisDirection(directions[index], SDL_GetGamepadAxis(device, axes[index]));
    }
};
}

struct GamepadInput::State {
    QTimer timer;
    std::map<SDL_JoystickID, Pad> devices;
    std::function<void()> devicesChanged, switchesChanged;
    uintptr_t guest = 0;
    Ports ports{};
    Routes routes{};
    bool focused = false, testing = false;
    bool topologyChanged = false, inputChanged = false;

    State(std::function<void()> devicesCallback, std::function<void()> switchesCallback)
        : devicesChanged(std::move(devicesCallback)), switchesChanged(std::move(switchesCallback))
    {
        timer.setTimerType(Qt::PreciseTimer);
        QObject::connect(&timer, &QTimer::timeout, &timer, [this] { poll(); });
        // Enumerate even if SDL does not queue added events for existing devices.
        int count = 0;
        auto *ids = SDL_GetGamepads(&count);
        if (ids) {
            std::sort(ids, ids + count);
            for (int index = 0; index < count; ++index)
                attach(ids[index]);
            SDL_free(ids);
        }
        refreshTimer();
    }

    ~State()
    {
        timer.stop();
        for (const auto &[id, pad] : devices)
            SDL_CloseGamepad(pad.device);
        SDL_QuitSubSystem(SDL_INIT_GAMEPAD);
    }

    void refreshTimer()
    {
        const int interval = devices.empty() ? idleInterval : focused ? guestInterval : testing ? testInterval : idleInterval;
        if (!timer.isActive() || timer.interval() != interval)
            timer.start(interval);
    }

    void attach(SDL_JoystickID id)
    {
        if (devices.count(id))
            return;
        auto *device = SDL_OpenGamepad(id);
        if (!device)
            return;
        Pad pad{device, {}, {}};
        if (!pad.hasControls()) {
            SDL_CloseGamepad(device);
            return;
        }
        char guid[33]{};
        SDL_GUIDToString(SDL_GetGamepadGUIDForID(id), guid, sizeof(guid));
        const char *serial = SDL_GetGamepadSerial(device);
        const auto fingerprint = serial && *serial ? QCryptographicHash::hash(serial, QCryptographicHash::Sha256).toHex() : QByteArray("none");
        const QString prefix = QStringLiteral("sdl:%1:%2:").arg(QString::fromLatin1(guid), QString::fromLatin1(fingerprint));
        // Identical controllers without serials get a slot in connection order.
        unsigned slot = 1;
        do {
            pad.key = prefix + QString::number(slot++);
        } while (std::any_of(devices.begin(), devices.end(), [&pad](const auto &entry) {
            return entry.second.key == pad.key;
        }));
        pad.refreshName();
        pad.sample();
        devices.emplace(id, std::move(pad));
        topologyChanged = true;
    }

    void detach(SDL_JoystickID id)
    {
        const auto it = devices.find(id);
        if (it == devices.end())
            return;
        SDL_CloseGamepad(it->second.device);
        devices.erase(it);
        topologyChanged = true;
    }

    Routes resolve(const Ports &selection, const Routes &preferred = {}) const
    {
        Routes result{};
        const auto available = [&result](SDL_JoystickID id) {
            return std::find(result.begin(), result.end(), id) == result.end();
        };
        for (unsigned port = 0; port < result.size(); ++port) {
            if (!selection[port].startsWith("sdl:"))
                continue;
            const auto pad = std::find_if(devices.begin(), devices.end(), [&](const auto &entry) {
                return entry.second.key == selection[port] && available(entry.first);
            });
            if (pad != devices.end())
                result[port] = pad->first;
        }
        for (unsigned port = 0; port < result.size(); ++port) {
            if (selection[port] == "auto" && devices.count(preferred[port]) && available(preferred[port]))
                result[port] = preferred[port];
        }
        for (unsigned port = 0; port < result.size(); ++port) {
            if (selection[port] != "auto" || result[port])
                continue;
            const auto pad = std::find_if(devices.begin(), devices.end(), [&](const auto &entry) {
                return available(entry.first);
            });
            if (pad != devices.end())
                result[port] = pad->first;
        }
        return result;
    }

    void assign()
    {
        const auto next = resolve(ports, routes);
        for (unsigned port = 0; port < routes.size(); ++port) {
            if (routes[port] == next[port])
                continue;
            msxGamepadAssign(guest, port, next[port] != 0);
            if (next[port] && focused)
                msxGamepadState(guest, port, devices.at(next[port]).switches(), true);
        }
        routes = next;
    }

    void publish(SDL_JoystickID id, uint8_t before)
    {
        const auto current = devices.at(id).switches();
        if (before == current)
            return;
        inputChanged = true;
        if (focused) {
            for (unsigned port = 0; port < routes.size(); ++port) {
                if (routes[port] == id)
                    msxGamepadState(guest, port, current, false);
            }
        }
    }

    void poll()
    {
        SDL_Event event;
        while (SDL_PollEvent(&event)) {
            switch (event.type) {
            case SDL_EVENT_GAMEPAD_ADDED:
                attach(event.gdevice.which);
                break;
            case SDL_EVENT_GAMEPAD_REMOVED:
                detach(event.gdevice.which);
                break;
            case SDL_EVENT_GAMEPAD_REMAPPED: {
                const auto it = devices.find(event.gdevice.which);
                if (it == devices.end()) {
                    attach(event.gdevice.which);
                } else if (!it->second.hasControls()) {
                    detach(it->first);
                } else {
                    auto &pad = it->second;
                    const auto before = pad.switches();
                    pad.refreshName();
                    pad.sample();
                    publish(it->first, before);
                    topologyChanged = true;
                }
                break;
            }
            case SDL_EVENT_GAMEPAD_BUTTON_DOWN:
            case SDL_EVENT_GAMEPAD_BUTTON_UP: {
                const auto it = devices.find(event.gbutton.which);
                const auto button = std::find_if(buttons.begin(), buttons.end(), [&event](auto entry) {
                    return entry.first == event.gbutton.button;
                });
                if (it != devices.end() && button != buttons.end()) {
                    auto &pad = it->second;
                    const auto before = pad.switches();
                    if (event.gbutton.down)
                        pad.pressed |= button->second;
                    else
                        pad.pressed &= ~button->second;
                    publish(it->first, before);
                }
                break;
            }
            case SDL_EVENT_GAMEPAD_AXIS_MOTION: {
                const auto it = devices.find(event.gaxis.which);
                const auto axis = std::find(axes.begin(), axes.end(), event.gaxis.axis);
                if (it != devices.end() && axis != axes.end()) {
                    auto &pad = it->second;
                    const auto before = pad.switches();
                    auto &direction = pad.directions[axis - axes.begin()];
                    direction = msxGamepadAxisDirection(direction, event.gaxis.value);
                    publish(it->first, before);
                }
                break;
            }
            default:
                break;
            }
        }
        if (std::exchange(topologyChanged, false)) {
            if (guest)
                assign();
            devicesChanged();
            inputChanged = true;
        }
        if (std::exchange(inputChanged, false))
            switchesChanged();
        refreshTimer();
    }
};

namespace {
QVariantMap testResult(const QString &device, unsigned port, const GamepadInput::Ports &ports)
{
    QString mode = device;
    if (device == "auto")
        mode = port == 0 && ports[1] != "keypad" ? "keypad" : "off";
    else if (device.startsWith("sdl:"))
        mode = "disconnected";
    return {{"Mode", mode}, {"State", 0}};
}
}

GamepadInput::GamepadInput(std::function<void()> devicesChanged, std::function<void()> switchesChanged)
{
    // Qt owns the window and decides whether input goes to the guest.
    SDL_SetHint(SDL_HINT_JOYSTICK_ALLOW_BACKGROUND_EVENTS, "1");
    if (SDL_InitSubSystem(SDL_INIT_GAMEPAD))
        m_state = std::make_unique<State>(std::move(devicesChanged), std::move(switchesChanged));
}

GamepadInput::~GamepadInput() = default;
bool GamepadInput::supported() const { return bool(m_state); }

QVariantList GamepadInput::controllers() const
{
    QVariantList result;
    if (!m_state)
        return result;
    for (const auto &[id, pad] : m_state->devices) {
        const auto total = std::count_if(m_state->devices.begin(), m_state->devices.end(), [&pad](const auto &entry) {
            return entry.second.name == pad.name;
        });
        QString label = pad.name;
        if (total > 1) {
            const auto index = std::count_if(m_state->devices.begin(), m_state->devices.find(id), [&pad](const auto &entry) {
                return entry.second.name == pad.name;
            });
            label += QStringLiteral(" (%1)").arg(index + 1);
        }
        result.append(QVariantMap{{"Value", pad.key}, {"Label", label}});
    }
    return result;
}

QVariantMap GamepadInput::test(const Ports &ports, unsigned port) const
{
    if (m_state) {
        const auto routes = m_state->resolve(ports, ports == m_state->ports ? m_state->routes : Routes{});
        if (const auto id = routes[port])
            return {{"Mode", "gamepad"}, {"State", m_state->devices.at(id).switches()}};
    }
    return testResult(ports[port], port, ports);
}

void GamepadInput::setGuest(uintptr_t guest, const Ports &ports)
{
    if (!m_state)
        return;
    auto &state = *m_state;
    if (state.guest) {
        for (unsigned port = 0; port < state.routes.size(); ++port) {
            if (state.routes[port])
                msxGamepadAssign(state.guest, port, false);
        }
    }
    state.focused = false;
    state.guest = guest;
    state.ports = ports;
    state.routes = {};
    if (guest) {
        state.poll();
        state.assign();
    }
    state.refreshTimer();
}

void GamepadInput::setPorts(const Ports &ports)
{
    if (!m_state || !m_state->guest || m_state->ports == ports)
        return;
    m_state->ports = ports;
    m_state->assign();
}

void GamepadInput::setFocused(bool focused)
{
    if (!m_state || !m_state->guest || m_state->focused == focused)
        return;
    auto &state = *m_state;
    state.focused = false;
    if (focused) {
        state.poll();
        state.focused = true;
        for (unsigned port = 0; port < state.routes.size(); ++port) {
            if (const auto id = state.routes[port])
                msxGamepadState(state.guest, port, state.devices.at(id).switches(), true);
        }
    }
    state.refreshTimer();
}

void GamepadInput::setTesting(bool testing)
{
    if (m_state) {
        m_state->testing = testing;
        m_state->refreshTimer();
    }
}
