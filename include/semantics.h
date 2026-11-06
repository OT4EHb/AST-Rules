#pragma once
#include <peglib.h>
#include <set>
#include <vector>
#include <string>
#include "contract.h"

// Таблица символов с поддержкой областей видимости.
struct SymbolTable {
    std::vector<std::set<std::string, StringLess>> scopes;

    SymbolTable() { scopes.push_back({}); }

    void push_scope() { scopes.push_back({}); }
    void pop_scope() { if (scopes.size() > 1) scopes.pop_back(); }

    void add_type(std::string_view name) { scopes.back().emplace(name); }

    bool is_type(std::string_view name) const {
        for (auto it = scopes.rbegin(); it != scopes.rend(); ++it) {
            if (it->count(name)) return true;
        }
        return false;
    }
};

// Извлекает первое имя Ident из узла.
std::string_view find_ident(const std::shared_ptr<peg::Ast> &node) {
    if (node->name == "Ident") return node->token;
    for (auto &child : node->nodes) {
        auto name = find_ident(child);
        if (!name.empty()) return name;
    }
    return "";
}

// Семантический проход: собирает type_decl, помечает type_use.
void semantic_pass(const std::shared_ptr<peg::Ast> &node,
                   const Contract &contract,
                   SymbolTable &symbols,
                   std::unordered_map<const peg::Ast *, bool> &resolved) {
    bool is_scope = contract.scopes.count(node->name) > 0;
    if (is_scope) symbols.push_scope();

    if (contract.type_decls.count(node->name) > 0) {
        std::string_view name = find_ident(node);
        if (!name.empty()) symbols.add_type(name);
    }

    if (contract.type_uses.count(node->name) > 0) {
        std::string_view name = find_ident(node);
        if (!name.empty()) {
            resolved[node.get()] = symbols.is_type(name);
        }
    }

    for (auto &child : node->nodes) {
        semantic_pass(child, contract, symbols, resolved);
    }

    if (is_scope) symbols.pop_scope();
}