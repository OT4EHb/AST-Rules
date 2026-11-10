#pragma once
#include <string>
#include <stdexcept>
#include "contract.h"

std::string merge_grammars(std::string_view core,
                           const Contract &contract,
                           std::string_view ext) {
    std::string combined;
    combined.reserve(core.size() + ext.size());
    combined = core;

    auto [ext_rules, ext_text] = extract_grammar(ext);
    Parser rule_parser{META_GRAMMAR_EXT};
    std::string replaced;
    {
        std::shared_ptr<peg::Ast> ast;
        if (!rule_parser->parse(ext_rules, ast)) {
            throw std::runtime_error("Failed to parse extention");
        }
        replaced = ast->nodes[0]->nodes[0]->token;
    }

    size_t pos = combined.find(contract.extension);
    if (pos == std::string::npos) {
        throw std::runtime_error("Extension point not found: " + contract.extension);
    }
    combined.replace(pos, contract.extension.size(), replaced);

    combined += "\n";
    combined += ext_text;
    return combined;
}