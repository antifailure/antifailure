# security

Masking no longer switches foreign keys off, so a rewritten key cannot leave its real value in a child table.

The replica role stops ON UPDATE CASCADE, so a remapped key that other tables reference kept the production value in those tables, including tables the masking plan never mentions. Foreign keys now stay enforced: a referenced column is rewritten only when the constraint is ON UPDATE CASCADE, and otherwise the run is refused before anything is written, naming the constraint. After masking, every foreign key in the database that touches a rewritten column is checked for child rows with no parent, and each table's triggers are read back to confirm they are in the state they were in before.
