#pragma once
#include <peglib.h>
#include <string>
#include <vector>
#include <algorithm>
#include <unordered_map>
#include "rules.h"

struct Replacement {
    size_t offset;
    size_t length;
    std::string text;
};

size_t line_col_to_offset(const std::string &text, size_t line, size_t col) {
    size_t offset = 0, current = 1;
    while (current < line && offset < text.size()) {
        if (text[offset] == '\n') ++current;
        ++offset;
    }
    return offset + (col - 1);
}

std::string find_ident_public(const std::shared_ptr<peg::Ast> &node) {
    if (node->name == "Ident") return std::string(node->token);
    for (auto &child : node->nodes) {
        auto name = find_ident_public(child);
        if (!name.empty()) return name;
    }
    return "";
}

void collect_replacements(const std::shared_ptr<peg::Ast> &node,
                          const std::vector<Rule> &rules,
                          const std::string &source,
                          const std::unordered_map<const peg::Ast *, bool> &resolved,
                          std::vector<Replacement> &out) {
    for (const auto &rule : rules) {
        bool matches = false;
        if (rule.match_kind == "node") {
            matches = (node->name == rule.match_value);
        }
        else if (rule.match_kind == "resolved") {
            auto it = resolved.find(node.get());
            bool is_res = (it != resolved.end() && it->second);
            matches = is_res && find_ident_public(node) == rule.match_value;
        }
        if (matches) {
            size_t offset = line_col_to_offset(source, node->line, node->column);
            size_t length = node->token.size();
            out.push_back({offset, length, rule.action_text});
            return;
        }
    }
    for (auto &child : node->nodes) {
        collect_replacements(child, rules, source, resolved, out);
    }
}

std::string apply_replacements(const std::string &source,
                               std::vector<Replacement> &repls) {
    std::sort(repls.begin(), repls.end(),
              [](const Replacement &a, const Replacement &b) {
        return a.offset > b.offset;
    });
    std::string result = source;
    for (const auto &r : repls) {
        result.replace(r.offset, r.length, r.text);
    }
    return result;
}