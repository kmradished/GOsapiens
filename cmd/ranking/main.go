package main

import (
	"flag"
	"log"
	"net"

	rankingv1 "github.com/kmradished/GOsapiens/api/ranking/v1"
	"github.com/kmradished/GOsapiens/internal/ranking"
	"google.golang.org/grpc"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:9091", "listen address")
	flag.Parse()

	listener, err := net.Listen("tcp", *addr)
	if err != nil {
		log.Fatal(err)
	}
	server := grpc.NewServer()
	rankingv1.RegisterRankingServiceServer(server, ranking.Server{})

	log.Printf("Ranking API listening on %s", listener.Addr())
	if err := server.Serve(listener); err != nil {
		log.Fatal(err)
	}
}
