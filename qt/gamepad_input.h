#pragma once

#include <QVariant>
#include <array>
#include <cstdint>
#include <functional>
#include <memory>

class GamepadInput
{
public:
    using Ports = std::array<QString, 2>;
    GamepadInput(std::function<void()> devicesChanged, std::function<void()> switchesChanged);
    ~GamepadInput();

    bool supported() const;
    QVariantList controllers() const;
    QVariantMap test(const Ports &ports, unsigned port) const;
    void setGuest(uintptr_t guest, const Ports &ports = {});
    void setPorts(const Ports &ports);
    void setFocused(bool focused);
    void setTesting(bool testing);

private:
    struct State;
    std::unique_ptr<State> m_state;
};
