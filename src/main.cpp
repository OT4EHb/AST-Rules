#include <iostream>
#include <fstream>
#include <sstream>
#include <stdexcept>
#include <peglib.h>

#include "contract.h"
#include "grammar_merge.h"
#include "semantics.h"
#include "rules.h"
#include "transform.h"

std::string read_file(const std::string &path) {
    std::ifstream f(path);
    if (!f) throw std::runtime_error("Cannot open: " + path);
    std::stringstream buf;
    buf << f.rdbuf();
    return buf.str();
}

int main(int argc, char **argv) {
    if (argc != 5) {
        std::cerr << "Usage: " << argv[0]
            << " <cpp.peg> <dsl.peg> <rules.meta> <input.cpp>\n";
        return 1;
    }

    try {
        // 1. Читаем входы
        std::string lang_grammar = read_file(argv[1]);   // cpp.peg
        std::string extension = read_file(argv[2]);   // dsl.peg
        std::string rules_text = read_file(argv[3]);   // rules.meta
        std::string source = read_file(argv[4]);   // sample.cpp

        // 2. Парсим контракт
        std::string_view grammar = extract_grammar(lang_grammar);
        Contract contract = parse_contract(lang_grammar);
        std::cerr << "Contract: entry=" << contract.entry << "\n";

        // 3. Парсим расширение (если есть @replace)
        Extension ext = parse_extension(extension);

        // 4. Объединяем грамматики
        std::string combined = merge_grammars(grammar, contract, ext);

        // 5. Парсим входной код
        peg::parser parser(combined);
        parser.enable_ast();

        std::shared_ptr<peg::Ast> ast;
        if (!parser.parse(source.c_str(), ast)) {
            std::cerr << "Failed to parse input\n";
            return 1;
        }

        // 6. Семантический проход
        std::unordered_map<const peg::Ast *, bool> resolved;
        SymbolTable symbols;
        semantic_pass(ast, contract, symbols, resolved);

        // 7. Парсим правила
        auto rules = parse_rules(rules_text);
        std::cerr << "Loaded " << rules.size() << " rule(s)\n";

        // 8. Собираем замены
        std::vector<Replacement> repls;
        collect_replacements(ast, rules, source, resolved, repls);
        std::cerr << "Found " << repls.size() << " replacement(s)\n";

        // 9. Применяем замены к исходному тексту
        std::string result = apply_replacements(source, repls);

        // 10. Выводим
        std::cout << result << "\n";

    }
    catch (const std::exception &e) {
        std::cerr << "Error: " << e.what() << "\n";
        return 1;
    }
    return 0;
}