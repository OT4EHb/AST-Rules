#pragma once
#include <string>
#include <stdexcept>
#include "contract.h"

// Заменяет правило target в core на соответствующее правило из ext.
// Если target не объявлен в контракте как extension_point — ошибка.
std::string merge_grammars(std::string_view core,
                           const Contract &contract,
                           const Extension &ext) {
    std::string combined = std::string(core);

    for (const auto &target : ext.replace_targets) {
        if (target != contract.extension_point) {
            throw std::runtime_error(
                "Rule not declared as extension point: " + target);
        }

        // Находим "target <-" в core и заменяем на правило из ext.
        // Простая реализация: ищем строку "target <-" и заменяем её
        // на "target <- ..." из ext.
        std::string marker = target + " ";
        size_t pos = combined.find(marker);
        if (pos == std::string::npos) {
            throw std::runtime_error("Extension point not found: " + target);
        }

        // Находим конец строки с target <- ...
        size_t line_end = combined.find('\n', pos);
        if (line_end == std::string::npos) line_end = combined.size();

        // Извлекаем правило target из ext
        size_t ext_pos = ext.rules.find(marker);
        if (ext_pos == std::string::npos) {
            throw std::runtime_error("@replace declared but rule not found: " + target);
        }
        size_t ext_end = ext.rules.find('\n', ext_pos);
        if (ext_end == std::string::npos) ext_end = ext.rules.size();

        std::string new_rule = ext.rules.substr(ext_pos, ext_end - ext_pos);
        combined.replace(pos, line_end - pos, new_rule);
    }

    // Добавляем остальные правила из ext (BFS, DFS) в конец
    combined += "\n\n" + ext.rules;

    return combined;
}