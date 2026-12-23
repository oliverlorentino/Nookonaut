package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/oliverlorentino/Nookonaut/apps/backend/internal/memory"
)

func database(parent context.Context) (*memory.Store, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	return memory.Open(ctx, os.Getenv("NOOK_DATABASE_URL"), env("NOOK_HOME_ID", "home"))
}
func erase(args []string) error {
	if (len(args) != 2 || args[0] == "all") && (len(args) != 1 || args[0] != "all") {
		return fmt.Errorf("usage: nookd erase all | erase fact|task|entity ID")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db, err := database(ctx)
	if err != nil {
		return err
	}
	defer db.Close()
	var id string
	if len(args) > 1 {
		id = args[1]
	}
	n, err := db.Erase(ctx, args[0], id)
	if err == nil {
		fmt.Printf("deleted %d facts\n", n)
	}
	return err
}
