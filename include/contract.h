#pragma once
#include <string>
#include <set>
#include <vector>
#include <stdexcept>
#include "parser.hpp"
#include "meta_grammar.h"
#include "string_less.h"

struct Contract {
    std::string entry;
    std::string extension;
    std::set<std::string, StringLess> type_decls;
    std::set<std::string, StringLess> type_uses;
    std::set<std::string, StringLess> identifiers;
    std::set<std::string, StringLess> scopes;
};

Contract parse_contract(std::string_view text) {
    Parser parser{META_GRAMMAR_LANG};

    std::shared_ptr<peg::Ast> ast;
    if (!parser->parse(text, ast)) {
        throw std::runtime_error("Failed to parse contract");
    }

    Contract c;
    for (auto &node : ast->nodes) {
        if (node->name == "Contract") {
            for (auto &kv : node->nodes) {
                std::string_view key = kv->nodes[0]->token;
                std::string_view val = kv->nodes[1]->token;
                if (key == "entry") c.entry = val;
                if (key == "extension") c.extension = val;
            }
        }
        if (node->name == "Semantics") {
            for (auto &kv : node->nodes) {
                if (kv->name != "SemKeyValue") continue;
                std::string_view key = kv->nodes[0]->token;
                std::set<std::string, StringLess> values;
                for (auto &id : kv->nodes[1]->nodes) {
                    if (id->name == "Ident")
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

std::pair<std::string_view,std::string_view> extract_grammar(std::string_view text) {
    size_t pos = text.find(KeyGrammar);
    if (pos == std::string::npos) {
        throw std::runtime_error("Missing " + std::string(KeyGrammar) + " marker");
    }
    return{
        text.substr(0, pos + strlen(KeyGrammar)),
        text.substr(pos + strlen(KeyGrammar))
    };
}