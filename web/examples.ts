export const examples: Record<
  string,
  { title: string; description: string; command: string; sessionNote?: string }
> = {
  Pipeline: {
    title: "Hamming graph · CSV pipeline",
    description:
      "Step 1 writes Hamming_3_2.csv. Step 2 reads the file and exports column C0 to Hamming_3_2_one.csv.",
    command:
      "orbiter -v 2 -define G -graph -Hamming 3 2 -end\\\n  -with G -do -graph_theoretic_activity -export_csv -end\norbiter -v 2 -csv_file_select_cols Hamming_3_2.csv _one C0",
  },
  Graph: {
    title: "Hamming graph",
    description: "Export the adjacency matrix of a Hamming graph as CSV.",
    command:
      "-v 2 -define G -graph -Hamming 3 2 -end\n-with G -do -graph_theoretic_activity -export_csv -end",
  },
  Set: {
    title: "Set of primes",
    description: "Define a set and display the symbol table.",
    command: '-v 2 -define S -set -here "2,3,5,7,11,13" -end\n-print_symbols',
  },
  Label: {
    title: "Set from a label",
    description:
      "Give data a name on its own line and use it as $(NAME) in the commands below.",
    command:
      'PRIMES="2,3,5,7,11,13"\norbiter -v 2 -define S -set -here $(PRIMES) -end\\\n  -print_symbols',
  },
  Report: {
    title: "GF(5) report",
    description: "Receive the TeX source and a compiled PDF.",
    command:
      "-v 3 -define F -finite_field -q 5 -end\n-with F -do -finite_field_activity -cheat_sheet_GF -end",
  },
  Tables: {
    title: "GF(5) tables",
    description: "Export the four field operation tables as CSV files.",
    command:
      "-v 3 -define F -finite_field -q 5 -end\n-with F -do -finite_field_activity -export_tables -end",
  },
  "CSV input": {
    title: "Select a CSV column",
    description:
      "Attach an Orbiter CSV named data file.csv with a column named B. This example exports that column.",
    command: '-v 2 -csv_file_select_cols "data file.csv" "_selected" B',
    sessionNote:
      "Upload a CSV named data file.csv with a column B in the Files panel first. The result appears under Results.",
  },
};
