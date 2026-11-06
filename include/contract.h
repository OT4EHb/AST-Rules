#pragma once
#include <peglib.h>
#include <string>
#include <set>
#include <vector>
#include <stdexcept>
#include "meta_grammar.h"
#include "string_less.h"

struct Contract {
    std::string entry;                          // "Program"
    std::string extension_point;                // "DslTerm"
    std::set<std::string, StringLess> type_decls;           // {"ClassDecl", ...}
    std::set<std::string, StringLess> type_uses;            // {"Type", ...}
    std::set<std::string, StringLess> identifiers;          // {"Ident"}
    std::set<std::string, StringLess> scopes;               // {"Block", ...}
};

struct Extension {
    std::vector<std::string> replace_targets;   // {"DslTerm"}
    std::string rules;                          // "DslTerm <- BFS / DFS\n..."
};

// Парсит @contract, @semantics, @replace из текста.
// Возвращает Contract и Extension (если @replace есть).
Contract parse_contract(std::string_view text) {
    peg::parser parser;
    parser.set_logger([](size_t line, size_t col, const std::string &msg, const std::string &rule) {
        std::cerr << "Ошибка парсинга на " << line << ":" << col
            << " - " << msg << " Rule: "<<rule<<"\n";
    });
    parser.load_grammar(META_GRAMMAR);
    parser.enable_ast();

    std::shared_ptr<peg::Ast> ast;
    size_t pos= text.find(KeyGrammar);
    if (pos == std::string::npos) {
        throw std::runtime_error("Missing " +std::string(KeyGrammar) +" marker");
    }
    if (!parser.parse(std::string_view(text.data(),pos+strlen(KeyGrammar)), ast)) {
        throw std::runtime_error("Failed to parse contract");
    }

    Contract c;
    for (auto &node : ast->nodes) {
        if (node->name == "Contract") {
            for (auto &kv : node->nodes) {
                if (kv->name != "KeyValue") continue;
                std::string_view key = kv->nodes[0]->token;
                std::string_view val = kv->nodes[1]->token;
                if (key == "entry") c.entry = val;
                if (key == "extension_point") c.extension_point = val;
            }
        }
        if (node->name == "Semantics") {
            for (auto &kv : node->nodes) {
                if (kv->name != "SemKeyValue") continue;
                std::string_view key = kv->nodes[0]->token;
                std::set<std::string, StringLess> values;
                for (auto &id : kv->nodes[1]->nodes) {
                    values.emplace(id->token);
                }
                if (key == "type_decl")    c.type_decls = values;
                if (key == "type_use")     c.type_uses = values;
                if (key == "identifier")   c.identifiers = values;
                if (key == "scope")        c.scopes = values;
            }
        }
    }
    return c;
}

Extension parse_extension(const std::string &text) {
    peg::parser parser(META_GRAMMAR);
    parser.enable_ast();

    std::shared_ptr<peg::Ast> ast;
    if (!parser.parse(text.c_str(), ast)) {
        throw std::runtime_error("Failed to parse extension");
    }

    Extension ext;
    for (auto &node : ast->nodes) {
        if (node->name == "Replace") {
            ext.replace_targets.emplace_back(node->nodes[0]->token);
        }
    }
    // Всё, что не @replace — это правила расширения.
    // Для простоты считаем, что ext.rules — весь текст после @replace.
    // В реальной реализации нужно вырезать @replace из текста.
    ext.rules = text;
    return ext;
}

std::string_view extract_grammar(std::string_view text) {
    size_t pos = text.find(KeyGrammar);
    return text.substr(pos + strlen(KeyGrammar));
}