#pragma once
#include <string>
#include <string_view>

// Прозрачный компаратор для std::set<std::string> и std::map<std::string, T>.
// Позволяет искать по std::string_view без создания временной std::string.
struct StringLess {
    using is_transparent = void;

    bool operator()(std::string_view a, std::string_view b) const noexcept {
        return a < b;
    }
};