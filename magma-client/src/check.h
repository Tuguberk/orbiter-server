// check.h - decides whether a Magma program may run on this machine.

#pragma once

#include <cstddef>
#include <stdexcept>
#include <string>

namespace magma_client {

const std::size_t max_code_size = 8 * 1024 * 1024;

// The name under which the runner stores the program.
const char *const program_file_name = "task.magma";

// The program is refused; what() names the line and the offending token.
class CheckError : public std::runtime_error {
public:
	using std::runtime_error::runtime_error;
};

// Accepts only what Orbiter's generators write (see the tables in check.cpp).
// Returns the name of the output file, throws CheckError otherwise.
std::string check_magma_code(const std::string &code);

}
